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

package otelcol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/tests/parity"
)

var _ parity.Adapter = (*Adapter)(nil)

func TestNew(t *testing.T) {
	assert.Equal(t, filepath.Dir("/some/bin/otelcol"), New("/some/bin/otelcol").InstallDir())

	t.Setenv(EnvBin, "/env/otelcol")
	assert.Equal(t, "/env/otelcol", New("").bin)

	os.Unsetenv(EnvBin)
	want := parity.ExecutableName(DefaultBin)
	assert.Equal(t, want, New("").bin)
}

func TestName(t *testing.T) {
	assert.Equal(t, "otelcol", New("x").Name())
}

func TestPrepareNoSources(t *testing.T) {
	// Neither a yaml nor a .conf tree is an error.
	err := New("bin").Prepare(t.TempDir(), nil)
	require.Error(t, err, "expected error when no config source resolves")
	// A staged file that is not on disk is an error.
	err = New("bin").Prepare(t.TempDir(), []string{"inputs.conf"})
	require.Error(t, err, "expected error for missing config dir")
}

// TestPrepareMultipleConfigs covers the core behavior: every *.yaml/*.yml file
// becomes a --config (sorted) and other files add none.
func TestPrepareMultipleConfigs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{ConfigFile, "override.yml", "notes.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600))
	}

	a := New("bin")
	require.NoError(t, a.Prepare(dir, []string{ConfigFile, "override.yml", "notes.txt"}))

	want := []string{
		"--config", filepath.Join(dir, ConfigFile), // config.yaml sorts before override.yml
		"--config", filepath.Join(dir, "override.yml"),
	}
	got := a.args()
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i], got[i])
	}
}

// TestPrepareConfDrivenCase: a case that ships only .conf files is configured
// from the sandbox tree alone, addressed with forward slashes so the URI is
// usable on Windows too.
func TestPrepareConfDrivenCase(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "inputs.conf"), []byte("x"), 0o600))

	a := New("bin")
	require.NoError(t, a.Prepare(dir, []string{"inputs.conf"}))

	want := "splunkconf://" + filepath.ToSlash(filepath.Join(dir, splunkHomeDir, "etc"))
	require.Len(t, a.configs, 1)
	assert.Equal(t, want, a.configs[0])
}

// TestFeatureGates: enabled gates follow the --config flags as a single
// comma-separated flag, each prefixed with +.
func TestFeatureGates(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigFile), []byte("x"), 0o600))
	a := New("bin").EnableFeatureGates("enableTARunner", "other")
	require.NoError(t, a.Prepare(dir, []string{ConfigFile}))
	want := []string{
		"--config", filepath.Join(dir, ConfigFile),
		"--feature-gates=+enableTARunner,+other",
	}
	got := a.args()
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i], got[i])
	}
}

// TestSplunkHome: a case's .conf files land in etc/system/local of a sandbox
// tree the process gets as SPLUNK_HOME. They are never a --config source
// themselves; the provider reaches them through the tree's URI.
func TestSplunkHome(t *testing.T) {
	dir := t.TempDir()
	confs := []string{"inputs.conf", "outputs.conf"}
	for _, f := range append([]string{ConfigFile}, confs...) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600))
	}

	a := New("bin")
	require.NoError(t, a.Prepare(dir, append([]string{ConfigFile}, confs...)))
	home := filepath.Join(dir, splunkHomeDir)
	for _, name := range confs {
		_, err := os.Stat(filepath.Join(home, "etc", "system", "local", name))
		require.NoError(t, err)
	}
	want := []string{
		"--config", filepath.Join(dir, ConfigFile),
		"--config", "splunkconf://" + filepath.ToSlash(filepath.Join(home, "etc")),
	}
	got := a.args()
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i], got[i])
	}
	env := a.env()
	require.NotEmpty(t, env)
	assert.Equal(t, "SPLUNK_HOME="+home, env[len(env)-1])
}

// TestNoConfNoSplunkHome: with no .conf files the child inherits the test's
// environment unchanged.
func TestNoConfNoSplunkHome(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigFile), []byte("x"), 0o600))
	a := New("bin")
	require.NoError(t, a.Prepare(dir, []string{ConfigFile}))
	assert.Nil(t, a.env())
}

func TestResolveBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "otelcol")
	want := path
	if parity.IsWindows() {
		t.Setenv("PATHEXT", ".EXE")
		want += ".exe"
	}
	require.NoError(t, os.WriteFile(want, nil, 0o700)) //nolint:gosec // LookPath needs an executable test file.
	got, err := New(path).ResolveBinary()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestStartBinNotFound(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "does-not-exist"))
	err := a.Start(context.Background())
	require.Error(t, err, "expected error when the binary does not exist")
}

func TestStopNoProcess(t *testing.T) {
	require.NoError(t, New("bin").Stop(context.Background()))
}

// TestStartStop launches a real long-running stub as the "binary" and confirms
// Stop terminates it. The stub is a shell script, so this runs on POSIX only.
func TestStartStop(t *testing.T) {
	if parity.IsWindows() {
		t.Skip("shell-script stub is POSIX only")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "otelcol")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700)) //nolint:gosec // test stub
	require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigFile), []byte("x"), 0o600))

	a := New(bin)
	require.NoError(t, a.Prepare(dir, []string{ConfigFile}))
	require.NoError(t, a.Start(context.Background()))
	require.NotNil(t, a.cmd)
	require.NotNil(t, a.cmd.Process)
	require.NoError(t, a.Stop(context.Background()))
	assert.Nil(t, a.cmd)
}

func TestCleanup(t *testing.T) {
	require.NoError(t, New("x").Cleanup())
}

// A bare filename is system config; a nested path is mirrored, so an app in the
// case's conf/ is an installed app in the sandbox $SPLUNK_HOME too.
func TestInstallConfLayout(t *testing.T) {
	dir := t.TempDir()
	rels := []string{"inputs.conf", "apps/my_app/local/inputs.conf"}
	for _, rel := range rels {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	}

	a := New("bin")
	require.NoError(t, a.installHome(dir, rels, nil))
	for _, want := range []string{
		filepath.Join("etc", "system", "local", "inputs.conf"),
		filepath.Join(
			"etc",
			"apps",
			"my_app",
			"local",
			"inputs.conf",
		),
	} {
		_, err := os.Stat(filepath.Join(a.splunkHome, want))
		require.NoError(t, err)
	}
}

// A non-config file lands at the path the case named it, relative to
// $SPLUNK_HOME rather than to etc/, and is executable.
func TestInstallHomePayload(t *testing.T) {
	dir := t.TempDir()
	rels := []string{"bin/scripts/hello.sh", "etc/apps/my_app/bin/run.sh"}
	for _, rel := range rels {
		stage(t, dir, rel)
	}

	a := New("bin")
	require.NoError(t, a.installHome(dir, nil, rels))
	for _, rel := range rels {
		info, err := os.Stat(filepath.Join(a.splunkHome, filepath.FromSlash(rel)))
		require.NoError(t, err)
		// Windows reports no execute bit for a regular file.
		if !parity.IsWindows() {
			assert.NotZero(t, info.Mode().Perm()&0o111, "%s execute bit should be set", rel)
		}
	}
}

// The sandbox home has var/lib/splunk, the default $SPLUNK_DB.
func TestInstallHomeCreatesSplunkDB(t *testing.T) {
	dir := t.TempDir()
	stage(t, dir, "inputs.conf")

	a := New("bin")
	require.NoError(t, a.installHome(dir, []string{"inputs.conf"}, nil))
	_, err := os.Stat(filepath.Join(a.splunkHome, "var", "lib", "splunk"))
	require.NoError(t, err)
}

// A payload file is installed but does not turn a collector-config case into a
// .conf one.
func TestPreparePayloadDoesNotAddConfRootURI(t *testing.T) {
	dir := t.TempDir()
	stage(t, dir, "config.yaml")
	stage(t, dir, "bin/scripts/hello.sh")

	a := New("bin")
	require.NoError(t, a.Prepare(dir, []string{"bin/scripts/hello.sh", "config.yaml"}))
	for _, c := range a.configs {
		assert.False(t, strings.HasPrefix(c, "splunkconf://"), "configs should not have splunkconf:// source")
	}
	assert.NotEmpty(t, a.splunkHome, "splunkHome should not be empty")
}

func stage(t *testing.T, dir, rel string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
}
