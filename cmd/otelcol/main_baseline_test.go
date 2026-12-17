// Copyright Splunk, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//      http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build baseline

package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateConfig(t *testing.T) {
	t.Run("baseline pipeline", func(t *testing.T) {
		configFile := filepath.Join("testdata", "baseline-valid-config.yaml")
		var stderr bytes.Buffer
		args := []string{"validate", "--config=" + configFile}
		require.Zero(t, run(args, &stderr), stderr.String())
	})

	t.Run("Splunk-specific component", func(t *testing.T) {
		configFile := filepath.Join("testdata", "baseline-invalid-component-config.yaml")
		var stderr bytes.Buffer
		args := []string{"validate", "--config=" + configFile}
		require.Equal(t, 1, run(args, &stderr))
		require.Contains(t, stderr.String(), `unknown type: "splunk_modinput"`)
	})
}
