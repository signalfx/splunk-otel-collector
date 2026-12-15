// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cyberarkconfigsource

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ccpRetriever struct {
	client   *http.Client
	params   map[string]string
	method   string
	endpoint url.URL
}

func newCCPRetriever(ctx context.Context, cfg *Config) (*ccpRetriever, error) {
	if cfg.CCP == nil {
		return nil, errors.New("ccp.endpoint is required in ccp mode")
	}
	settings := cfg.CCP
	endpoint, err := url.Parse(settings.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		strings.Contains(settings.Endpoint, "#") || !strings.HasSuffix(strings.ToLower(endpoint.Path), "/api/accounts") {
		return nil, errors.New("ccp.endpoint must be an HTTPS Accounts URL ending in /api/Accounts without credentials, query, or fragment")
	}
	method := strings.ToUpper(settings.RequestMethod)
	if method == "" {
		method = http.MethodPost
	}
	if method != http.MethodPost && method != http.MethodGet {
		return nil, errors.New("ccp.request_method must be post or get")
	}

	params := map[string]string{"AppID": cfg.AppID}
	if cfg.Query != "" {
		params["Query"] = cfg.Query
		params["QueryFormat"] = "Exact"
	} else {
		params["Safe"] = cfg.Safe
		params["Object"] = cfg.Object
		if cfg.Folder != "" {
			params["Folder"] = cfg.Folder
		}
	}
	if cfg.Reason != "" {
		params["Reason"] = cfg.Reason
	}
	if method == http.MethodGet {
		for key, value := range params {
			if strings.ContainsAny(value, "+&%") {
				return nil, fmt.Errorf("CCP GET does not support +, & or %% in %s values", key)
			}
		}
	}

	tlsSettings := settings.TLS
	if tlsSettings.Insecure || tlsSettings.InsecureSkipVerify {
		return nil, errors.New("ccp.tls must verify the server certificate")
	}
	if validationErr := tlsSettings.Validate(); validationErr != nil {
		return nil, errors.New("invalid ccp.tls settings")
	}
	tlsConfig, err := tlsSettings.LoadTLSConfig(ctx)
	if err != nil || tlsConfig == nil {
		return nil, errors.New("could not load ccp.tls trust or client certificate material")
	}
	if tlsConfig.MinVersion < tls.VersionTLS12 {
		return nil, errors.New("ccp.tls requires TLS version 1.2 or later")
	}

	// Use HTTP/1.1 for compatibility with existing IIS deployments.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		TLSClientConfig:        tlsConfig,
		Protocols:              protocols,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: maxResponseBytes,
		// A new handshake lets configtls see updated file-based client certificates.
		DisableKeepAlives: tlsSettings.ReloadInterval > 0,
	}
	return &ccpRetriever{
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		endpoint: *endpoint,
		method:   method,
		params:   params,
	}, nil
}

func (r *ccpRetriever) closeIdleConnections() { r.client.CloseIdleConnections() }

func (r *ccpRetriever) retrieve(ctx context.Context) (map[string]string, error) {
	endpoint := r.endpoint
	var body io.Reader
	if r.method == http.MethodPost {
		payload := make(map[string]any, len(r.params)+1)
		for key, value := range r.params {
			payload[key] = value
		}
		payload["FailRequestOnPasswordChange"] = true
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, &retrievalError{kind: failureRequest, operation: "encode CCP request", cause: err}
		}
		body = bytes.NewReader(data)
	} else {
		query := make(url.Values, len(r.params)+1)
		for key, value := range r.params {
			query.Set(key, value)
		}
		query.Set("FailRequestOnPasswordChange", "true")
		endpoint.RawQuery = query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, r.method, endpoint.String(), body)
	if err != nil {
		return nil, &retrievalError{kind: failureRequest, operation: "build CCP request", cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var verifyErr *tls.CertificateVerificationError
		if errors.As(err, &verifyErr) {
			return nil, &retrievalError{kind: failureTLS}
		}
		return nil, &retrievalError{kind: failureTransient}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &retrievalError{kind: failureTransient, status: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, ccpFailure(resp, data)
	}
	if len(data) > maxResponseBytes {
		return nil, &retrievalError{kind: failureResponse, status: resp.StatusCode}
	}
	fields, err := parseCCPOutput(data)
	if err != nil {
		failure := retrievalFailure(err)
		failure.status = resp.StatusCode
		return nil, failure
	}
	return fields, nil
}

func ccpFailure(resp *http.Response, body []byte) *retrievalError {
	failure := &retrievalError{kind: failureRequest}
	var envelope struct {
		Code string `json:"ErrorCode"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if recognized := vendorFailure(envelope.Code); recognized != nil {
			failure = recognized
		}
	}
	if failure.code == "" {
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			failure.kind = failureAuth
		case resp.StatusCode == http.StatusNotFound:
			failure.kind = failureNotFound
		case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			failure.kind = failureTransient
		}
	}
	failure.status = resp.StatusCode
	if failure.kind == failureTransient {
		failure.retryAfter = retryAfter(resp.Header.Get("Retry-After"))
	}
	return failure
}

func retryAfter(header string) time.Duration {
	if seconds, err := strconv.ParseInt(header, 10, 64); err == nil && seconds > 0 {
		return time.Duration(min(seconds, int64(maxPollBackoff/time.Second))) * time.Second
	}
	if date, err := http.ParseTime(header); err == nil {
		return min(maxPollBackoff, max(0, time.Until(date)))
	}
	return 0
}

var ccpFields = map[string]string{
	"content": "Password", "username": "UserName", "address": "Address", "database": "Database",
	"port": "Port", "safe": "Safe", "folder": "Folder", "name": "Name", "object": "Object",
}

func parseCCPOutput(data []byte) (map[string]string, error) {
	failure := &retrievalError{kind: failureResponse}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, failure
	}
	seen := map[string]bool{}
	fields := map[string]string{}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, failure
		}
		key = strings.ToLower(key)
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, failure
		}
		field, known := ccpFields[key]
		if !known && key != "passwordchangeinprocess" && key != "errorcode" {
			continue
		}
		if seen[key] {
			return nil, failure
		}
		seen[key] = true
		if key == "errorcode" {
			return nil, failure
		}
		if bytes.Equal(raw, []byte("null")) {
			continue
		}
		value, ok := ccpFieldValue(key, raw)
		if !ok {
			return nil, failure
		}
		if key == "passwordchangeinprocess" {
			if err := checkRotationFlag(value); err != nil {
				return nil, err
			}
			continue
		}
		fields[field] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, failure
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, failure
	}
	if object, ok := fields["Object"]; ok {
		if name, hasName := fields["Name"]; hasName && name != object {
			return nil, failure
		}
		fields["Name"] = object
		delete(fields, "Object")
	}
	return fields, nil
}

func ccpFieldValue(key string, data json.RawMessage) (string, bool) {
	var value string
	if json.Unmarshal(data, &value) == nil {
		return value, true
	}
	switch key {
	case "passwordchangeinprocess":
		var flag bool
		if json.Unmarshal(data, &flag) == nil {
			return strconv.FormatBool(flag), true
		}
	case "port":
		var port uint16
		if json.Unmarshal(data, &port) == nil {
			return strconv.FormatUint(uint64(port), 10), true
		}
	}
	return "", false
}
