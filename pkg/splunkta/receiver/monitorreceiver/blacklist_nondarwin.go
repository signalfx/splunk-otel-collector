// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package monitorreceiver

import "runtime"

func pathCaseInsensitive(string) bool {
	return runtime.GOOS == "windows"
}
