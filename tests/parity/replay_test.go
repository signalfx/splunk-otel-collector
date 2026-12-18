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

package parity_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/tests/parity"
	"github.com/signalfx/splunk-otel-collector/tests/parity/adapter/otelcol"
	"github.com/signalfx/splunk-otel-collector/tests/parity/adapter/uf"
	splunkbackend "github.com/signalfx/splunk-otel-collector/tests/parity/backend/splunk"
)

// update needs a UF install (PARITY_UF_DIR); a normal run does not. Prefer
// `make update-goldens`, which installs the pinned UF and sets it.
var update = flag.Bool("update", false, "regenerate golden files by running the UF oracle")

// taRunnerGate registers the splunk_* wrapper receivers the provider emits.
const taRunnerGate = "enableTARunner"

// confDir is the case subdirectory holding the Splunk .conf structure.
const confDir = "conf"

// indexFor names a case's index after its directory. Cases share one Splunk
// container and the readback is scoped by index, so each needs its own or it
// would capture the events of every case that ran before it. Directory names are
// unique already and, being lowercase and dash-separated, are valid index names.
func indexFor(casePath string) string {
	return "parity_" + filepath.Base(filepath.Dir(casePath))
}

func validateParityBinary(updateGoldens bool) (skip bool, err error) {
	if updateGoldens {
		adapter := uf.New("")
		if adapter.InstallDir() == "" {
			return false, fmt.Errorf("-update needs a UF install (set %s or run make update-goldens)", uf.EnvInstallDir)
		}
		if _, err := exec.LookPath(adapter.BinaryPath()); err != nil {
			return false, fmt.Errorf("UF binary unavailable at %s: %w", adapter.BinaryPath(), err)
		}
		return false, nil
	}

	if _, err := otelcol.New("").ResolveBinary(); err != nil {
		if os.Getenv(otelcol.EnvBin) == "" && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound)) {
			// Skip if the collector binary is missing from the default location and was not
			// explicitly configured (EnvBin not set). If explicitly configured, fail instead.
			return true, fmt.Errorf("default %w", err)
		}
		return false, err
	}
	return false, nil
}

// TestParity runs the otelcol candidate for each case into a real Splunk and
// asserts the events it lands match the case's golden on the asserted fields.
// With -update it instead regenerates the goldens from the UF oracle and stops.
func TestParity(t *testing.T) {
	skip, err := validateParityBinary(*update)
	if err != nil {
		if skip {
			t.Skip(err)
		}
		require.NoError(t, err)
	}

	paths, err := filepath.Glob("tests/*/test.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, paths, "no cases found under tests/")

	// The indexes have to exist before any agent forwards, so they are created at
	// backend startup.
	indexes := make([]string, len(paths))
	for i, path := range paths {
		indexes[i] = indexFor(path)
	}

	ctx := context.Background()
	backend := splunkbackend.New(splunkbackend.Config{Indexes: indexes})
	if backend.External() {
		t.Log("using an existing Splunk from the environment")
	} else {
		t.Log("starting Splunk in Docker (first run pulls the image; can take a few minutes)")
	}
	require.NoError(t, backend.Start(ctx), "start backend")
	t.Cleanup(func() { backend.Stop(context.Background()) })

	opts := parity.RunOptions{
		Quiescence: 3 * time.Second,
		Timeout:    90 * time.Second,
	}

	for i, path := range paths {
		c, err := parity.LoadCase(path)
		require.NoError(t, err, "load %s", path)
		index := indexes[i]
		t.Run(c.Name, func(t *testing.T) {
			if !supportsOS(c) {
				t.Skipf("case does not target %s", currentOS())
			}

			goldenPath := filepath.Join(filepath.Dir(path), parity.GoldenFile)

			// Generating is not a verdict on the candidate: write the golden, stop,
			// and let the reviewed golden be replayed on a normal run.
			if *update {
				regenerateGolden(ctx, t, c, caseConf(t, path), index, backend, goldenPath, opts)
				return
			}

			golden, err := parity.LoadGolden(goldenPath)
			require.NoError(t, err, "load golden (run with -update to generate)")

			ucRecs, err := parity.RunAgent(ctx, c, candidateRun(t, path, index), backend, opts)
			require.NoError(t, err, "run otelcol candidate")

			// The golden holds only the asserted fields, so SubsetValidator
			// compares the candidate on exactly those fields and ignores the rest.
			assertMatch(t, parity.SubsetValidator{}.Validate(golden, ucRecs), golden, ucRecs)
		})
	}
}

func TestValidateParityBinary(t *testing.T) {
	testDir := filepath.Join(t.TempDir(), "tests", "parity")
	require.NoError(t, os.MkdirAll(testDir, 0o750))
	t.Chdir(testDir)
	missing := filepath.Join(testDir, "missing")

	for _, tc := range []struct {
		name, ufDir, collector, wantError string
		updateGoldens, skip               bool
	}{
		{
			name:          "update requires UF directory",
			updateGoldens: true,
			wantError:     "-update needs a UF install",
		},
		{
			name:          "update requires UF binary",
			updateGoldens: true,
			ufDir:         missing,
			wantError:     "UF binary unavailable",
		},
		{
			name:      "explicit collector is required",
			collector: missing,
			wantError: "otelcol binary unavailable",
		},
		{
			name:      "missing default collector is optional",
			skip:      true,
			wantError: "default otelcol binary unavailable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(uf.EnvInstallDir, tc.ufDir)
			t.Setenv(otelcol.EnvBin, tc.collector)
			skip, err := validateParityBinary(tc.updateGoldens)
			require.Equal(t, tc.skip, skip)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantError)
		})
	}
}

// splunkIndexName is what Splunk accepts for an index: lowercase letters,
// digits, underscores and hyphens, not leading with an underscore or hyphen.
var splunkIndexName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// TestCases checks every case directory is complete without needing Docker or a
// UF, so a missing or renamed case file fails fast instead of after a Splunk
// container has booted.
func TestCases(t *testing.T) {
	cases, err := filepath.Glob("tests/*/test.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, cases, "no cases found under tests/")
	for _, path := range cases {
		dir := filepath.Base(filepath.Dir(path))
		t.Run(dir, func(t *testing.T) {
			// The directory names the case's index, so it has to be a legal one.
			require.True(t, splunkIndexName.MatchString(dir), "directory %q is not usable as a Splunk index name", dir)
			c, err := parity.LoadCase(path)
			require.NoError(t, err, "load")
			require.NotEmpty(t, c.Name, "name is empty")

			caseConf(t, path)
			require.NotEmpty(t, caseFile(t, path, parity.GoldenFile), parity.GoldenFile+" is empty")
			// collector.yaml is optional, but present and empty is a mistake.
			if config, ok := optionalCaseFile(t, path, collectorConfigFile); ok {
				require.NotEmpty(t, config, collectorConfigFile+" is empty")
			}
		})
	}
}

// TestCandidateRun covers which files each kind of case hands the candidate: a
// case with a collector.yaml is configured from it alone, a case without one
// from its conf/, with the case's outputs.conf replaced by [hecout].
func TestCandidateRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, confDir), 0o755))
	for name, body := range map[string]string{
		"inputs.conf":  "[monitor://foo.txt]\n",
		"outputs.conf": "[httpout]\nuri = ${HEC_ENDPOINT}\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, confDir, name), []byte(body), 0o600))
	}
	casePath := filepath.Join(dir, "test.yaml")

	want := map[string]string{
		"inputs.conf": "[monitor://foo.txt]\n",
		outputsConf:   hecOutConf,
	}
	got := candidateRun(t, casePath, "parity_uc").ConfigFiles
	require.True(t, maps.Equal(got, want), "conf-driven case files")

	// A payload file is handed to the candidate alongside the .conf files.
	script := "#!/bin/sh\necho hi\n"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, confDir, "bin", "scripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, confDir, "bin", "scripts", "hello.sh"), []byte(script), 0o600))
	want["bin/scripts/hello.sh"] = script
	got = candidateRun(t, casePath, "parity_uc").ConfigFiles
	require.True(t, maps.Equal(got, want), "case files with a payload")

	require.NoError(t, os.WriteFile(filepath.Join(dir, collectorConfigFile), []byte("receivers:\n"), 0o600))
	want = map[string]string{otelcol.ConfigFile: "receivers:\n"}
	got = candidateRun(t, casePath, "parity_uc").ConfigFiles
	require.True(t, maps.Equal(got, want), "collector.yaml case files")
}

// collectorConfigFile is the case file that opts a case out of being configured
// from its conf/.
const collectorConfigFile = "collector.yaml"

// candidateRun builds the candidate's AgentRun: from the case's collector.yaml
// when it has one, otherwise from the same conf/ the oracle reads.
func candidateRun(t *testing.T, casePath, index string) parity.AgentRun {
	t.Helper()
	if config, ok := optionalCaseFile(t, casePath, collectorConfigFile); ok {
		return parity.AgentRun{
			Adapter:     otelcol.New(""),
			ConfigFiles: map[string]string{otelcol.ConfigFile: config},
			Index:       index,
		}
	}
	return parity.AgentRun{
		Adapter:     otelcol.New("").EnableFeatureGates(taRunnerGate),
		ConfigFiles: splunkconfFiles(caseConf(t, casePath)),
		Index:       index,
	}
}

// outputsConf is the one conf file the candidate does not take from the case.
const outputsConf = "outputs.conf"

// hecOutConf is the candidate's output side: the provider maps [hecout] and not
// the oracle's [httpout], so it needs a stanza the case's conf does not carry.
const hecOutConf = `[hecout]
uri = ${HEC_ENDPOINT}
httpEventCollectorToken = ${HEC_TOKEN}
`

// splunkconfFiles is a conf-driven case's candidate config: the case's own .conf
// files, with its outputs.conf replaced.
func splunkconfFiles(confFiles map[string]string) map[string]string {
	files := map[string]string{outputsConf: hecOutConf}
	for name, body := range confFiles {
		if name == outputsConf {
			continue
		}
		files[name] = body
	}
	return files
}

// caseFile reads one of the case's agent config files. Both agents take their
// config from the case directory so a case can vary either side.
func caseFile(t *testing.T, casePath, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(casePath), name))
	require.NoError(t, err, "read %s", name)
	return string(b)
}

// optionalCaseFile reads a case file that a case need not have, reporting
// whether it was there.
func optionalCaseFile(t *testing.T, casePath, name string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(casePath), name))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	require.NoError(t, err, "read %s", name)
	return string(b), true
}

// caseConf reads the case's conf/ directory, the Splunk .conf structure the
// oracle is configured from and, for a case without a collector.yaml, the
// candidate too. Every file is read, not only *.conf, so a case can ship a
// payload file for the agent to run.
func caseConf(t *testing.T, casePath string) map[string]string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(casePath), confDir)
	files := map[string]string{}
	confCount := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if strings.HasSuffix(d.Name(), ".conf") {
			confCount++
		}
		b, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		assert.NotEmpty(t, b, "%s is empty", path)
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	require.NoError(t, err)
	// A payload file configures nothing, so a case still needs a .conf.
	require.NotZero(t, confCount, "no *.conf files in %s", dir)
	return files
}

// regenerateGolden runs the UF oracle and writes its events to the golden,
// reduced to the fields the case selects.
func regenerateGolden(ctx context.Context, t *testing.T, c *parity.Case, ufConf map[string]string, index string, backend parity.Backend, goldenPath string, opts parity.RunOptions) {
	t.Helper()
	ufRun := parity.AgentRun{
		Adapter:     uf.New(""),
		ConfigFiles: ufConf,
		Index:       index,
	}
	ufRecs, err := parity.RunAgent(ctx, c, ufRun, backend, opts)
	require.NoError(t, err, "run UF oracle")
	require.NotEmpty(t, ufRecs, "UF landed no events; not writing an empty %s", goldenPath)
	require.NoError(t, parity.WriteGolden(goldenPath, ufRecs, c.Expected), "write golden")
	t.Logf("regenerated %s from UF (%d record(s))", goldenPath, len(ufRecs))
}

func assertMatch(t *testing.T, res parity.Result, golden, candidate []parity.Record) {
	t.Helper()
	if res.Match {
		return
	}
	for _, m := range res.Mismatches {
		assert.Fail(t, "record mismatch", "record %d field %q: golden %q, got %q", m.Record, m.Field, m.Expected, m.Actual)
	}
	t.Logf("golden: %+v", golden)
	t.Logf("candidate landed %d record(s): %+v", len(candidate), candidate)
}

func currentOS() string { return runtime.GOOS }

func supportsOS(c *parity.Case) bool {
	if len(c.OS) == 0 {
		return true
	}
	for _, o := range c.OS {
		if o == currentOS() {
			return true
		}
	}
	return false
}
