// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package scriptedinput

import (
	"os"
	"syscall"
)

func terminateProcess(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}
