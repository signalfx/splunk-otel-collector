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
	"errors"
	"fmt"
	"time"
)

type failureKind string

const (
	failureRotation  failureKind = "rotation_in_progress"
	failureTransient failureKind = "provider_unavailable"
	failureAuth      failureKind = "authentication_or_permission"
	failureTLS       failureKind = "tls_verification"
	failureNotFound  failureKind = "account_not_found"
	failureAmbiguous failureKind = "ambiguous_account"
	failureRequest   failureKind = "invalid_request"
	failureResponse  failureKind = "invalid_response"
	failureProperty  failureKind = "missing_property"
	failureSDK       failureKind = "sdk_failure"
)

// retrievalError formats safe details for logging. Its cause can contain
// request data and is available through errors.Is and errors.As.
type retrievalError struct {
	cause      error
	kind       failureKind
	operation  string
	code       string
	status     int
	retryAfter time.Duration
}

func (e *retrievalError) Error() string {
	message := "retrieval failed: " + string(e.kind)
	if e.operation != "" {
		message += " (" + e.operation + ")"
	}
	if e.status != 0 {
		message += fmt.Sprintf(" (HTTP %d)", e.status)
	}
	if e.code != "" {
		message += " (" + e.code + ")"
	}
	return message
}

func (e *retrievalError) Unwrap() error {
	return e.cause
}

func retrievalFailure(err error) *retrievalError {
	var failure *retrievalError
	if errors.As(err, &failure) {
		return failure
	}
	return &retrievalError{kind: failureTransient}
}

func vendorFailure(code string) *retrievalError {
	var kind failureKind
	switch code {
	case "APPAP282E":
		kind = failureRotation
	case "APPAP007E", "APPBC007E":
		kind = failureTransient
	case "APPAP306E", "APPAP307E", "APPAP008E", "APPAP133E", "APPAP330E":
		kind = failureAuth
	case "APPAP004E":
		kind = failureNotFound
	case "APPAP227E", "APPAP228E", "APPAP229E", "APPAP251E":
		kind = failureAmbiguous
	case "AIMWS030E", "AIMWS031E", "APPAP081E", "CASVL010E":
		kind = failureRequest
	default:
		return nil
	}
	return &retrievalError{kind: kind, code: code}
}
