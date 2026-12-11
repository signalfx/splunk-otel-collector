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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateConfig(t *testing.T) {
	const config = `
receivers:
  otlp:
    protocols:
      http:
        endpoint: 127.0.0.1:4318
exporters:
  debug:
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [debug]
`

	t.Run("baseline pipeline", func(t *testing.T) {
		configFile := filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(configFile, []byte(config), 0o600))

		var stderr bytes.Buffer
		require.Zero(t, run([]string{"validate", "--config=" + configFile}, &stderr), stderr.String())
	})

	t.Run("Splunk-specific component", func(t *testing.T) {
		var stderr bytes.Buffer
		args := []string{"validate", "--config=yaml:" + strings.ReplaceAll(config, "debug", "splunk_modinput")}
		require.Equal(t, 1, run(args, &stderr))
		require.Contains(t, stderr.String(), `unknown type: "splunk_modinput"`)
	})
}
