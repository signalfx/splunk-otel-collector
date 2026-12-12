// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package monitorreceiver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/fileconsumer/attrs"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	fileinput "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/input/file"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/pipeline"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/testutil"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/pdata/pcommon"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/filter"
)

// TestMonitorDirectoryWithSplunkRegexWhitelist tests the exact Splunk_TA_nix default stanza
// merged with a local overlay that only sets disabled=0 and index:
//
//	[monitor:///var/log]                          # default TA layer
//	whitelist=(\.log|log$|messages|secure|auth|mesg$|cron$|acpid$|\.out)
//	blacklist=(lastlog|anaconda\.syslog)
//
// The whitelist/blacklist values are PCRE regexes. InputConfig converts this simple
// whitelist to discovery globs, while BaseConfig retains a filter operator that applies
// the original regex against log.file.path.
func TestMonitorDirectoryWithSplunkRegexWhitelist(t *testing.T) {
	tempDir := t.TempDir()

	// Exact values from Splunk_TA_nix default/inputs.conf
	const whitelist = `(\.log|log$|messages|secure|auth|mesg$|cron$|acpid$|\.out)`
	const blacklist = `(lastlog|anaconda\.syslog)`

	cfg := Config{
		Input: conf.Input{
			Configuration: conf.Configuration{
				Stanza: conf.Stanza{
					Name: "monitor://" + tempDir,
					Params: conf.Params{
						conf.Param{Name: "whitelist", Value: whitelist},
						conf.Param{Name: "blacklist", Value: blacklist},
						conf.Param{Name: "index", Value: "otel_nix"},
					},
				},
			},
		},
	}
	logger, _ := zap.NewDevelopment()
	c := monitor{logger: logger}.InputConfig(cfg)
	fileConfig, ok := c.Builder.(*fileinput.Config)
	require.True(t, ok)
	if filepath.Separator == '/' {
		require.ElementsMatch(t, []string{
			filepath.Join(tempDir, "*.log*"),
			filepath.Join(tempDir, "*log"),
			filepath.Join(tempDir, "*messages*"),
			filepath.Join(tempDir, "*secure*"),
			filepath.Join(tempDir, "*auth*"),
			filepath.Join(tempDir, "*mesg"),
			filepath.Join(tempDir, "*cron"),
			filepath.Join(tempDir, "*acpid"),
			filepath.Join(tempDir, "*.out*"),
		}, fileConfig.Include)
		require.ElementsMatch(t, []string{
			filepath.Join(tempDir, "*lastlog*"),
			filepath.Join(tempDir, "*anaconda.syslog*"),
		}, fileConfig.Exclude)
	} else {
		// Regex-to-glob conversion is deliberately limited to Unix paths. Other
		// platforms retain broad discovery and the downstream regex operators.
		require.Equal(t, []string{filepath.Join(tempDir, "*")}, fileConfig.Include)
		require.Empty(t, fileConfig.Exclude)
	}
	o, err := c.Build(component.TelemetrySettings{
		Logger:         logger,
		TracerProvider: nooptrace.NewTracerProvider(),
		MeterProvider:  noopmetric.NewMeterProvider(),
		Resource:       pcommon.NewResource(),
	})
	require.NoError(t, err)
	output := testutil.NewFakeOutput(t)
	o.SetOutputIDs([]string{"fake"})
	require.NoError(t, o.SetOutputs([]operator.Operator{output}))
	require.NoError(t, o.Start(nil))
	defer func() { require.NoError(t, o.Stop()) }()

	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "syslog.log"), []byte("line1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "auth"), []byte("line2\n"), 0o644))

	// Both files match globs derived from the whitelist and must be ingested.
	received := map[string]bool{}
	deadline := time.After(3 * time.Second)
	for len(received) < 2 {
		select {
		case got := <-output.Received:
			name, _ := got.Attributes["log.file.name"].(string)
			received[name] = true
		case <-deadline:
			t.Fatalf("timeout waiting for files; got: %v", received)
		}
	}
	require.True(t, received["syslog.log"], "expected syslog.log to be ingested")
	require.True(t, received["auth"], "expected auth to be ingested")
}

// TestMonitorDirectoryEmptyWhitelist mirrors the real-life Splunk_TA_nix stanza after the
// overlay sets whitelist= (empty) to bypass the Splunk regex value that is not a valid glob:
//
//	[monitor:///var/log]
//	whitelist=
//	blacklist=
//
// An empty whitelist on a plain directory path must expand to dir/* so that filelog
// can actually match files. Without this expansion the operator receives a bare directory
// path which never matches any file.
func TestMonitorDirectoryEmptyWhitelist(t *testing.T) {
	tempDir := t.TempDir()

	cfg := Config{
		Input: conf.Input{
			Configuration: conf.Configuration{
				Stanza: conf.Stanza{
					Name: "monitor://" + tempDir,
					Params: conf.Params{
						conf.Param{Name: "whitelist", Value: ""},
						conf.Param{Name: "blacklist", Value: ""},
						conf.Param{Name: "index", Value: "otel_nix"},
					},
				},
			},
		},
	}
	logger, _ := zap.NewDevelopment()
	c := monitor{logger: logger}.InputConfig(cfg)
	o, err := c.Build(component.TelemetrySettings{
		Logger:         logger,
		TracerProvider: nooptrace.NewTracerProvider(),
		MeterProvider:  noopmetric.NewMeterProvider(),
		Resource:       pcommon.NewResource(),
	})
	require.NoError(t, err)
	output := testutil.NewFakeOutput(t)
	o.SetOutputIDs([]string{"fake"})
	require.NoError(t, o.SetOutputs([]operator.Operator{output}))
	require.NoError(t, o.Start(nil))
	defer func() { require.NoError(t, o.Stop()) }()

	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "syslog"), []byte("hello log\n"), 0o644))
	received := <-output.Received
	require.Equal(t, "hello log", received.Body)
	// InputConfig sets the raw "index" attribute; renameMetadata (wired by the adapter)
	// moves it to "com.splunk.index" in the full pipeline.
	require.Equal(t, "otel_nix", received.Attributes["index"])
}

// TestMonitorDirectoryNoWhitelist covers the case where the local overlay only
// sets disabled=0 and index, and the TA default has no whitelist param at all.
// The receiver must detect that the path is a directory and expand it to dir/*.
func TestMonitorDirectoryNoWhitelist(t *testing.T) {
	tempDir := t.TempDir()

	cfg := Config{
		Input: conf.Input{
			Configuration: conf.Configuration{
				Stanza: conf.Stanza{
					Name: "monitor://" + tempDir,
					Params: conf.Params{
						conf.Param{Name: "index", Value: "otel_nix"},
					},
				},
			},
		},
	}
	logger, _ := zap.NewDevelopment()
	c := monitor{logger: logger}.InputConfig(cfg)
	o, err := c.Build(component.TelemetrySettings{
		Logger:         logger,
		TracerProvider: nooptrace.NewTracerProvider(),
		MeterProvider:  noopmetric.NewMeterProvider(),
		Resource:       pcommon.NewResource(),
	})
	require.NoError(t, err)
	output := testutil.NewFakeOutput(t)
	o.SetOutputIDs([]string{"fake"})
	require.NoError(t, o.SetOutputs([]operator.Operator{output}))
	require.NoError(t, o.Start(nil))
	defer func() { require.NoError(t, o.Stop()) }()

	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "syslog"), []byte("hello log\n"), 0o644))
	received := <-output.Received
	require.Equal(t, "hello log", received.Body)
}

// TestReadFile covers how file content is split into event bodies. Splunk
// indexes a line without its terminator, so the bodies carry no "\n", but
// whitespace within the line is content and survives.
func TestReadFile(t *testing.T) {
	for _, tt := range []struct {
		name    string
		content string
		want    []string
	}{
		{
			name:    "terminator dropped",
			content: "foo\n",
			want:    []string{"foo"},
		},
		{
			name:    "one event per line",
			content: "foo\nbar\nbaz\n",
			want:    []string{"foo", "bar", "baz"},
		},
		{
			name:    "surrounding spaces are content",
			content: "  foo  \n",
			want:    []string{"  foo  "},
		},
		{
			name:    "carriage return dropped with the terminator",
			content: "foo\r\n",
			want:    []string{"foo"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tempDir := t.TempDir()
			cfg := Config{
				Input: conf.Input{
					Configuration: conf.Configuration{
						Stanza: conf.Stanza{
							Name: fmt.Sprintf("monitor://%s%c%s", tempDir, filepath.Separator, "foo.txt"),
							App:  "",
							Params: conf.Params{
								conf.Param{
									Name:  "host",
									Value: "myhost",
								},
							},
						},
					},
				},
			}
			logger, _ := zap.NewDevelopment()
			c := monitor{logger: logger}.InputConfig(cfg)
			o, err := c.Build(component.TelemetrySettings{
				Logger:         logger,
				TracerProvider: nooptrace.NewTracerProvider(),
				MeterProvider:  noopmetric.NewMeterProvider(),
				Resource:       pcommon.NewResource(),
			})
			require.NoError(t, err)
			output := testutil.NewFakeOutput(t)
			o.SetOutputIDs([]string{"fake"})
			require.NoError(t, o.SetOutputs([]operator.Operator{
				output,
			}))
			require.NoError(t, o.Start(nil))
			defer func() {
				require.NoError(t, o.Stop())
			}()

			require.NoError(t, os.WriteFile(filepath.Join(tempDir, "foo.txt"), []byte(tt.content), 0o600))
			got := make([]string, 0, len(tt.want))
			for range tt.want {
				got = append(got, (<-output.Received).Body.(string))
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestRenameMetadata(t *testing.T) {
	ops := renameMetadata()
	output := testutil.NewFakeOutput(t)
	pipe, err := pipeline.Config{
		Operators:     ops,
		DefaultOutput: output,
	}.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	require.NoError(t, pipe.Start(nil))
	defer func() {
		require.NoError(t, pipe.Stop())
	}()
	require.NoError(t, pipe.Operators()[0].Process(context.Background(), &entry.Entry{
		Attributes: map[string]any{
			"source":     "src",
			"sourcetype": "srctype",
			"host":       "foo",
		},
	}))

	result := <-output.Received
	require.Equal(t, "src", result.Attributes["com.splunk.source"])
	require.Equal(t, "srctype", result.Attributes["com.splunk.sourcetype"])
	require.Equal(t, "foo", result.Attributes["host.name"])
}

// TestPCREWhitelistFilter verifies that createWhitelistFilterOperator passes entries
// whose log.file.path matches the regex and drops those that don't.
func TestPCREWhitelistFilter(t *testing.T) {
	const regex = `(\.log|log$|messages|secure|auth)`
	ops := []operator.Config{filter.NewWhitelistOperator(regex)}
	output := testutil.NewFakeOutput(t)
	pipe, err := pipeline.Config{
		Operators:     ops,
		DefaultOutput: output,
	}.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	require.NoError(t, pipe.Start(nil))
	defer func() { require.NoError(t, pipe.Stop()) }()

	send := func(path string) {
		require.NoError(t, pipe.Operators()[0].Process(context.Background(), &entry.Entry{
			Attributes: map[string]any{"log.file.path": path},
		}))
	}

	send("/var/log/syslog.log") // matches \.log — should pass
	send("/var/log/auth")       // matches auth — should pass
	send("/var/log/wtmp")       // does not match any alternative — should be dropped

	// Collect with timeout
	received := map[string]bool{}
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case e := <-output.Received:
			received[e.Attributes["log.file.path"].(string)] = true
		case <-deadline:
			goto done
		}
	}
done:
	require.True(t, received["/var/log/syslog.log"], "syslog.log should pass whitelist")
	require.True(t, received["/var/log/auth"], "auth should pass whitelist")
	require.False(t, received["/var/log/wtmp"], "wtmp should be dropped by whitelist")
}

// TestPCREBlacklistFilter verifies that createBlacklistFilterOperator drops entries
// whose log.file.path matches the regex and passes those that don't.
func TestPCREBlacklistFilter(t *testing.T) {
	const regex = `(lastlog|anaconda\.syslog)`
	ops := []operator.Config{filter.NewBlacklistOperator(regex)}
	output := testutil.NewFakeOutput(t)
	pipe, err := pipeline.Config{
		Operators:     ops,
		DefaultOutput: output,
	}.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	require.NoError(t, pipe.Start(nil))
	defer func() { require.NoError(t, pipe.Stop()) }()

	send := func(path string) {
		require.NoError(t, pipe.Operators()[0].Process(context.Background(), &entry.Entry{
			Attributes: map[string]any{"log.file.path": path},
		}))
	}

	send("/var/log/syslog.log")      // not in blacklist — should pass
	send("/var/log/lastlog")         // matches blacklist — should be dropped
	send("/var/log/anaconda.syslog") // matches blacklist — should be dropped

	received := map[string]bool{}
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case e := <-output.Received:
			received[e.Attributes["log.file.path"].(string)] = true
		case <-deadline:
			goto done
		}
	}
done:
	require.True(t, received["/var/log/syslog.log"], "syslog.log should pass blacklist")
	require.False(t, received["/var/log/lastlog"], "lastlog should be dropped by blacklist")
	require.False(t, received["/var/log/anaconda.syslog"], "anaconda.syslog should be dropped by blacklist")
}

func TestGlobalBlacklistDropsDirectAndResolvedPaths(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "private[foo].log")
	allowed := filepath.Join(dir, "keep.log")
	require.NoError(t, os.WriteFile(blocked, []byte("private"), 0o600))
	require.NoError(t, os.WriteFile(allowed, []byte("keep"), 0o600))
	realBlocked, err := filepath.EvalSymlinks(blocked)
	require.NoError(t, err)
	realAllowed, err := filepath.EvalSymlinks(allowed)
	require.NoError(t, err)

	cfg := Config{
		BlacklistPaths: []string{filepath.Join(dir, "private[foo]")},
	}
	ops := monitor{}.BaseConfig(cfg).Operators
	output := testutil.NewFakeOutput(t)
	pipe, err := pipeline.Config{
		Operators:     ops,
		DefaultOutput: output,
	}.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	require.NoError(t, pipe.Start(nil))
	t.Cleanup(func() { require.NoError(t, pipe.Stop()) })

	asEntry := func(name, resolved, body string) *entry.Entry {
		return &entry.Entry{Attributes: map[string]any{
			attrs.LogFilePath: name, attrs.LogFilePathResolved: resolved,
		}, Body: body}
	}
	entries := []*entry.Entry{
		asEntry(blocked, realBlocked, "blocked"),
		asEntry("", "", "no path"),
		asEntry(filepath.Join(dir, "removed.log"), "", "unresolved path"),
		asEntry(allowed, realAllowed, "allowed"),
	}
	if runtime.GOOS != "windows" {
		alias := filepath.Join(dir, "innocent.log")
		require.NoError(t, os.Symlink(blocked, alias))
		entries = append(entries, asEntry(alias, realBlocked, "blocked alias"))
	}
	require.NoError(t, pipe.Operators()[0].ProcessBatch(t.Context(), entries))

	select {
	case got := <-output.Received:
		require.Equal(t, "allowed", got.Body)
		require.Equal(t, allowed, got.Attributes["com.splunk.source"])
		require.NotContains(t, got.Attributes, attrs.LogFilePathResolved)
	case <-time.After(time.Second):
		t.Fatal("expected the allowed log")
	}
	select {
	case got := <-output.Received:
		t.Fatalf("unexpected event body: %v", got.Body)
	default:
	}
}
