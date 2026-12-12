// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package monitorreceiver

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func pathCaseInsensitive(prefix string) bool {
	// _PC_CASE_SENSITIVE from Darwin's <sys/unistd.h> is not exported by x/sys.
	const pcCaseSensitive = 11
	// A prefix may end in a partial file or directory name. The deepest
	// existing parent determines how that name is looked up.
	for dir := filepath.Dir(filepath.Clean(prefix)); ; {
		value, err := unix.Pathconf(dir, pcCaseSensitive)
		if err == nil {
			return value != 1
		}
		parent := filepath.Dir(dir)
		if dir == parent || !errors.Is(err, os.ErrNotExist) {
			// If the case policy is unavailable, keep excluding case variants.
			return true
		}
		dir = parent
	}
}
