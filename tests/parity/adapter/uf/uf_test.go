// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package uf

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/tests/parity"
)

var _ parity.Adapter = (*Adapter)(nil)

func TestNew(t *testing.T) {
	assert.Equal(t, "/opt/uf", New("/opt/uf").InstallDir())

	t.Setenv(EnvInstallDir, "/from/env")
	assert.Equal(t, "/from/env", New("").InstallDir())

	// Explicit dir wins over the environment.
	assert.Equal(t, "/explicit", New("/explicit").InstallDir())
}

func TestName(t *testing.T) {
	assert.Equal(t, "UF", New("/opt/uf").Name())
}

func TestBinaryPath(t *testing.T) {
	got := New("/opt/uf").BinaryPath()
	want := filepath.Join("/opt/uf", "bin", parity.ExecutableName("splunk"))
	assert.Equal(t, want, got)
}

// TestPrepareCopiesConfsAndCleanup covers the whole install/restore cycle:
// Prepare copies only .conf files into etc/system/local, and Cleanup removes
// files that did not exist before while restoring the original contents of one
// that did.
func TestPrepareCopiesConfsAndCleanup(t *testing.T) {
	install := t.TempDir()
	localDir := filepath.Join(install, "etc", "system", "local")
	require.NoError(t, os.MkdirAll(localDir, 0o700))
	// A pre-existing inputs.conf that Prepare will overwrite and Cleanup restore.
	require.NoError(t, os.WriteFile(filepath.Join(localDir, "inputs.conf"), []byte("original"), 0o600))
	require.NoError(t, os.Chmod(filepath.Join(localDir, "inputs.conf"), 0o644))
	origInfo, statErr := os.Stat(filepath.Join(localDir, "inputs.conf"))
	require.NoError(t, statErr)

	configDir := t.TempDir()
	writeFile(t, filepath.Join(configDir, "inputs.conf"), "new-inputs")
	writeFile(t, filepath.Join(configDir, "outputs.conf"), "new-outputs")
	writeFile(t, filepath.Join(configDir, "notes.txt"), "payload") // not a .conf
	writeFile(t, filepath.Join(configDir, "apps", "my_app", "local", "inputs.conf"), "app-inputs")

	a := New(install)
	require.NoError(t, a.Prepare(configDir, []string{
		"inputs.conf", "outputs.conf", "notes.txt", "apps/my_app/local/inputs.conf",
	}))

	// A nested path installs as an app rather than as system config.
	appInputs := filepath.Join(install, "etc", "apps", "my_app", "local", "inputs.conf")
	assert.Equal(t, "app-inputs", readFile(t, appInputs))

	assert.Equal(t, "new-inputs", readFile(t, filepath.Join(localDir, "inputs.conf")))
	assert.Equal(t, "new-outputs", readFile(t, filepath.Join(localDir, "outputs.conf")))
	_, err := os.Stat(filepath.Join(localDir, "notes.txt"))
	assert.True(t, os.IsNotExist(err), "non-conf file should not be installed as system config")
	assert.Equal(t, "payload", readFile(t, filepath.Join(install, "notes.txt")))

	require.NoError(t, a.Cleanup())
	// Pre-existing file restored to its original contents and mode.
	assert.Equal(t, "original", readFile(t, filepath.Join(localDir, "inputs.conf")))
	info, statErr := os.Stat(filepath.Join(localDir, "inputs.conf"))
	require.NoError(t, statErr)
	assert.Equal(t, origInfo.Mode(), info.Mode())
	// Newly created file removed.
	_, err = os.Stat(filepath.Join(localDir, "outputs.conf"))
	assert.True(t, os.IsNotExist(err), "outputs.conf should be removed on cleanup")
	// An installed app takes its directories with it, so the next case does not
	// run against an install carrying an extra app.
	_, err = os.Stat(filepath.Join(install, "etc", "apps"))
	assert.True(t, os.IsNotExist(err), "etc/apps should be removed on cleanup")
	// Cleanup is idempotent: a second call is a no-op.
	require.NoError(t, a.Cleanup())
}

// A payload file installs executable, and Cleanup removes it along with the
// directories it created.
func TestPreparePayloadIsExecutableAndRestored(t *testing.T) {
	install := t.TempDir()
	configDir := t.TempDir()
	rel := "bin/scripts/hello.sh"
	writeFile(t, filepath.Join(configDir, filepath.FromSlash(rel)), "#!/bin/sh\necho hi\n")

	a := New(install)
	require.NoError(t, a.Prepare(configDir, []string{rel}))

	installed := filepath.Join(install, filepath.FromSlash(rel))
	info, err := os.Stat(installed)
	require.NoError(t, err)
	// Windows reports no execute bit for a regular file.
	if !parity.IsWindows() {
		assert.NotZero(t, info.Mode().Perm()&0o111, "execute bit should be set")
	}

	require.NoError(t, a.Cleanup())
	_, err = os.Stat(filepath.Join(install, "bin"))
	assert.True(t, os.IsNotExist(err), "bin/ should be removed on cleanup")
}

// A collector config belongs to the candidate, not the UF, so it is skipped
// rather than installed as a payload file.
func TestPrepareSkipsCollectorConfig(t *testing.T) {
	install := t.TempDir()
	configDir := t.TempDir()
	writeFile(t, filepath.Join(configDir, "config.yaml"), "receivers: {}")

	a := New(install)
	require.NoError(t, a.Prepare(configDir, []string{"config.yaml"}))
	_, err := os.Stat(filepath.Join(install, "config.yaml"))
	assert.True(t, os.IsNotExist(err), "a collector config should not be installed into the UF")
}

// A file the runner says it staged but that is not on disk means the two
// disagree, which must surface rather than install nothing.
func TestPrepareMissingStagedFile(t *testing.T) {
	a := New(t.TempDir())
	err := a.Prepare(t.TempDir(), []string{"inputs.conf"})
	require.Error(t, err, "expected an error for a staged file that is absent")
}

// TestStartStop puts a shell-script stub at bin/splunk and drives it through
// Start and Stop, so the exec path (run) is exercised without a real UF. POSIX
// only, since the stub is a shell script.
func TestStartStop(t *testing.T) {
	if parity.IsWindows() {
		t.Skip("shell-script stub is POSIX only")
	}
	install := t.TempDir()
	binDir := filepath.Join(install, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	// Echoes its args (so `start ...` and `stop` both exit 0), used for both.
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "splunk"), []byte("#!/bin/sh\necho \"$@\"\n"), 0o700)) //nolint:gosec // test stub

	a := New(install)
	require.NoError(t, a.Start(context.Background()))
	require.NoError(t, a.Stop(context.Background()))
}

func TestRunError(t *testing.T) {
	if parity.IsWindows() {
		t.Skip("shell-script stub is POSIX only")
	}
	install := t.TempDir()
	binDir := filepath.Join(install, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "splunk"), []byte("#!/bin/sh\nexit 1\n"), 0o700)) //nolint:gosec // test stub
	err := New(install).Start(context.Background())
	require.Error(t, err, "expected error when splunk exits non-zero")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// A bare filename is system config, the way every case has worked; a nested
// path is mirrored, so a case can install an app under etc/apps.
func TestConfPath(t *testing.T) {
	a := &Adapter{installDir: filepath.Join("install", "uf")}
	for _, tt := range []struct {
		rel  string
		want string
	}{
		{
			rel:  "inputs.conf",
			want: filepath.Join("install", "uf", "etc", "system", "local", "inputs.conf"),
		},
		{
			rel:  "outputs.conf",
			want: filepath.Join("install", "uf", "etc", "system", "local", "outputs.conf"),
		},
		{
			rel:  "apps/my_app/local/inputs.conf",
			want: filepath.Join("install", "uf", "etc", "apps", "my_app", "local", "inputs.conf"),
		},
	} {
		t.Run(tt.rel, func(t *testing.T) {
			assert.Equal(t, tt.want, a.confPath(tt.rel))
		})
	}
}
