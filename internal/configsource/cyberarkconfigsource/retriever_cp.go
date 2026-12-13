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
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// The delimiter must not occur in a credential or property returned by the SDK.
const outputDelimiter = "@#@"

const maxResponseBytes = 64 << 10

type outputField struct {
	key  string
	attr string
}

var outputFields = []outputField{
	{key: "Password", attr: "Password"},
	{key: "UserName", attr: "PassProps.UserName"},
	{key: "Address", attr: "PassProps.Address"},
	{key: "Database", attr: "PassProps.Database"},
	{key: "Port", attr: "PassProps.Port"},
	{key: "Name", attr: "Name"},
	{key: "Safe", attr: "Safe"},
	{key: "Folder", attr: "Folder"},
	{key: "PasswordChangeInProcess", attr: "PasswordChangeInProcess"},
}

type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

type cpRetriever struct {
	runner     commandRunner
	binaryPath string
	appID      string
	query      string
	reason     string
}

func newCPRetriever(cfg *Config) *cpRetriever {
	binaryPath := cfg.BinaryPath
	if binaryPath == "" {
		binaryPath = defaultBinaryPath
	}
	query := cfg.Query
	if query == "" {
		query = "Safe=" + cfg.Safe
		if cfg.Folder != "" {
			query += ";Folder=" + cfg.Folder
		}
		query += ";Object=" + cfg.Object
	}
	return &cpRetriever{
		runner:     execCommandRunner,
		binaryPath: binaryPath,
		appID:      cfg.AppID,
		query:      query,
		reason:     cfg.Reason,
	}
}

func (r *cpRetriever) buildArgs() []string {
	prefix := "-"
	if runtime.GOOS == "windows" {
		prefix = "/"
	}
	attrs := make([]string, 0, len(outputFields))
	for _, f := range outputFields {
		attrs = append(attrs, f.attr)
	}
	args := []string{
		"GetPassword",
		prefix + "p", "AppDescs.AppID=" + r.appID,
		prefix + "p", "Query=" + r.query,
		prefix + "p", "QueryFormat=Exact",
		prefix + "p", "FailRequestOnPasswordChange=true",
		prefix + "o", strings.Join(attrs, ","),
		prefix + "d", outputDelimiter,
	}
	if r.reason != "" {
		args = append(args, prefix+"p", "Reason="+r.reason)
	}
	return args
}

func (r *cpRetriever) retrieve(ctx context.Context) (map[string]string, error) {
	out, err := r.runner(ctx, r.binaryPath, r.buildArgs()...)
	if err != nil {
		var failure *retrievalError
		if errors.As(err, &failure) {
			return nil, failure
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &retrievalError{kind: failureSDK}
	}
	return parseCPOutput(out)
}

func parseCPOutput(out []byte) (map[string]string, error) {
	parts := strings.Split(strings.TrimRight(string(out), "\r\n"), outputDelimiter)
	if len(parts) != len(outputFields) {
		return nil, &retrievalError{kind: failureResponse}
	}
	fields := make(map[string]string, len(parts)-1)
	for i, field := range outputFields {
		value := parts[i]
		switch field.key {
		case "PasswordChangeInProcess":
			if err := checkRotationFlag(value); err != nil {
				return nil, err
			}
		case "Password":
			fields[field.key] = value
		default:
			if value == "<na>" {
				continue
			}
			if value == "<null>" {
				value = ""
			}
			fields[field.key] = value
		}
	}
	return fields, nil
}

func checkRotationFlag(value string) error {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "false":
		return nil
	case "true":
		return &retrievalError{kind: failureRotation}
	default:
		return &retrievalError{kind: failureResponse}
	}
}

var vendorCodePattern = regexp.MustCompile("\\b[A-Z]{5}[0-9]{3}[A-Z]\\b")

// sdkOutput caps retained command output while letting the child finish writing.
type sdkOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *sdkOutput) Write(p []byte) (int, error) {
	size := len(p)
	if room := maxResponseBytes - b.buffer.Len(); size > room {
		p = p[:room]
		b.overflow = true
	}
	_, _ = b.buffer.Write(p)
	return size, nil
}

func execCommandRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	// #nosec G204 -- the executable is configured by the operator and the SDK receives separate arguments.
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	var stdout, stderr sdkOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for _, output := range [][]byte{stderr.buffer.Bytes(), stdout.buffer.Bytes()} {
			for _, match := range vendorCodePattern.FindAll(output, -1) {
				if failure := vendorFailure(string(match)); failure != nil {
					return nil, failure
				}
			}
		}
		return nil, &retrievalError{kind: failureSDK}
	}
	if stdout.overflow {
		return nil, &retrievalError{kind: failureResponse}
	}
	return stdout.buffer.Bytes(), nil
}
