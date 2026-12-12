// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunkconf

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

type settingsMapper struct {
	receiver.Factory
	mapResolved   func(Conf, string, map[string]conf.Params, conf.Map, string) (map[string]component.Config, map[string][]string, error)
	inputGlobals  []string
	serverStanzas []string
	bindIP        bool
}

func (m settingsMapper) MapInputs(Conf) (map[string]component.Config, error) {
	panic("the provider must use the settings mapper")
}

func (m settingsMapper) InputMapperSettings(Conf) ([]string, []string, bool) {
	return m.inputGlobals, m.serverStanzas, m.bindIP
}

func (m settingsMapper) MapInputsWithSettings(tree Conf, root string, globals map[string]conf.Params, server conf.Map, bindIP string) (map[string]component.Config, map[string][]string, error) {
	return m.mapResolved(tree, root, globals, server, bindIP)
}

func TestInputSettingsAndGroupedClaims(t *testing.T) {
	root := t.TempDir()
	for rel, body := range map[string]string{
		"system/default/inputs.conf": "[default]\ndisabled=true\n[SSL]\nrequireClientCert=true\n[splunktcp]\nacceptFrom=!*\n",
		"system/local/inputs.conf":   "[tcp:1514]\ndisabled=false\n[tcp://127.0.0.1:1514]\ndisabled=false\n[script://ignored]\ndisabled=false",
		"system/default/server.conf": "[sslConfig]\nsslRootCAPath=default.pem\n[general]\nlistenOnIPv6=yes\n[excluded]\nkey=value\n",
		"system/local/server.conf":   "[sslConfig]\nsslRootCAPath=local.pem\n",
		"splunk-launch.conf":         "SPLUNK_BINDIP=127.0.0.1\n",
	} {
		path := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	t.Setenv("SPLUNK_BINDIP", "127.0.0.2")
	dirs := ConfRootDirs(root)
	inputs, schemeDefaults, err := ReadInputs(dirs)
	require.NoError(t, err)
	tree, err := newConf(root, inputs, schemeDefaults, zap.NewNop())
	require.NoError(t, err)
	typeID := component.MustNewType("test_raw")
	mapper := settingsMapper{
		Factory:       receiver.NewFactory(typeID, func() component.Config { return &struct{}{} }),
		inputGlobals:  []string{"SSL", "splunktcp"},
		serverStanzas: []string{"general", "sslConfig", "missing"},
		bindIP:        true,
	}
	mapper.mapResolved = func(got Conf, confRoot string, globals map[string]conf.Params, server conf.Map, bindIP string) (map[string]component.Config, map[string][]string, error) {
		require.Equal(t, tree, got)
		require.Equal(t, root, confRoot)
		require.True(t, globals["SSL"].Bool("requireClientCert", false))
		acl := globals["splunktcp"].Get("acceptFrom")
		require.NotNil(t, acl)
		require.Equal(t, "!*", acl.Value)
		require.Len(t, server, 2)
		require.Equal(t, "local.pem", server["sslConfig"]["sslRootCAPath"])
		require.Equal(t, "yes", server["general"]["listenOnIPv6"])
		require.Equal(t, "127.0.0.1", bindIP)
		return map[string]component.Config{"one-raw-socket": &struct{}{}},
			map[string][]string{"one-raw-socket": {"tcp:1514", "tcp://127.0.0.1:1514"}}, nil
	}
	p := &provider{inputMappers: []MappingReceiverFactory{mapper}}
	source := inputSource{root: root, dirs: dirs, beforeFiltering: inputs}
	out, skipped, err := p.mapInputs(tree, source)
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Equal(t, "test_raw/"+stableName("one-raw-socket"), out[0].id)
	require.Equal(t, []string{"script://ignored"}, skipped)

	p.inputMappers = append(p.inputMappers, mapper)
	_, _, err = p.mapInputs(tree, source)
	require.ErrorContains(t, err, "claimed by both")
}

func TestProviderRetainsRequestedInputDefaults(t *testing.T) {
	root := t.TempDir()
	for rel, body := range map[string]string{
		"system/default/inputs.conf": "[default]\nhost=shared-default\ndisabled=true\n[SSL]\nrequireClientCert=true\n" +
			"[tcp:1514]\nhost=listener\ndisabled=false\n[tcp:1515]\nsource=disabled\n[WinEventLog]\ninterval=60\n" +
			"[WinEventLog://Application]\ninterval=15\n",
		"system/local/inputs.conf":  "[default]\nhost=shared-local\n[WinEventLog]\ninterval=30\n",
		"system/local/outputs.conf": "[tcpout:primary]\nserver=127.0.0.1:9997\n",
	} {
		path := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	mapper := settingsMapper{
		Factory:      receiver.NewFactory(component.MustNewType("test_raw"), func() component.Config { return &struct{}{} }),
		inputGlobals: []string{"default", "WinEventLog", "SSL", "missing"},
		mapResolved: func(tree Conf, _ string, globals map[string]conf.Params, _ conf.Map, _ string) (map[string]component.Config, map[string][]string, error) {
			require.Len(t, globals, 3)
			require.Equal(t, &conf.Param{Name: "host", Value: "shared-local"}, globals["default"].Get("host"))
			require.True(t, globals["default"].Bool("disabled", false))
			require.Equal(t, &conf.Param{Name: "interval", Value: "30"}, globals["WinEventLog"].Get("interval"))
			require.Nil(t, globals["WinEventLog"].Get("host"))
			require.True(t, globals["SSL"].Bool("requireClientCert", false))
			require.True(t, globals["SSL"].Bool("disabled", false))

			require.Len(t, tree.Inputs, 2)
			raw, modular := tree.Inputs[0].Configuration.Stanza, tree.Inputs[1].Configuration.Stanza
			require.Equal(t, "tcp:1514", raw.Name)
			require.Equal(t, &conf.Param{Name: "host", Value: "listener"}, raw.Params.Get("host"))
			require.Equal(t, "WinEventLog://Application", modular.Name)
			require.Equal(t, &conf.Param{Name: "interval", Value: "15"}, modular.Params.Get("interval"))
			require.Equal(t, &conf.Param{Name: "host", Value: "shared-local"}, modular.Params.Get("host"))
			return map[string]component.Config{"socket": &struct{}{}}, map[string][]string{"socket": {raw.Name}}, nil
		},
	}
	p := &provider{
		logger:       zap.NewNop(),
		inputMappers: []MappingReceiverFactory{mapper},
		outputMappers: []MappingExporterFactory{
			outStub("test_output", map[string]component.Config{"tcpout:primary": &struct{}{}}, nil),
		},
	}
	fragment, err := p.build(root, "uf")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"test_raw/" + stableName("socket"): map[string]any{}}, fragment["receivers"])
}

func TestMapInputsRejectsNilMapper(t *testing.T) {
	var typedNil *settingsMapper
	for _, tt := range []struct {
		mapper MappingReceiverFactory
		name   string
	}{
		{name: "nil interface"},
		{name: "nil factory pointer", mapper: typedNil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &provider{inputMappers: []MappingReceiverFactory{tt.mapper}}
			_, _, err := p.mapInputs(Conf{}, inputSource{})
			require.EqualError(t, err, "splunkconf: input mapper 1 is nil")
		})
	}
}

func TestMapInputsRejectsInvalidSettingsFiles(t *testing.T) {
	for _, tt := range []struct {
		name    string
		file    string
		wantErr string
		dir     bool
	}{
		{name: "unreadable server settings", file: "server.conf", wantErr: "read server.conf:", dir: true},
		{name: "malformed server settings", file: "server.conf", wantErr: "cannot parse server.conf"},
		{name: "unreadable bind settings", file: "splunk-launch.conf", wantErr: "read splunk-launch.conf:", dir: true},
		{name: "malformed bind settings", file: "splunk-launch.conf", wantErr: "cannot parse splunk-launch.conf"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, tt.file)
			if tt.dir {
				require.NoError(t, os.Mkdir(path, 0o700))
			} else {
				require.NoError(t, os.WriteFile(path, []byte("[unclosed\n"), 0o600))
			}
			mapper := settingsMapper{
				Factory: receiver.NewFactory(component.MustNewType("test_raw"), func() component.Config { return &struct{}{} }),
				mapResolved: func(Conf, string, map[string]conf.Params, conf.Map, string) (map[string]component.Config, map[string][]string, error) {
					t.Fatal("mapper must not run after requested settings fail to load")
					return nil, nil, nil
				},
				bindIP: tt.file == "splunk-launch.conf",
			}
			if tt.file == "server.conf" {
				mapper.serverStanzas = []string{"sslConfig"}
			}
			p := &provider{inputMappers: []MappingReceiverFactory{mapper}}
			out, _, err := p.mapInputs(Conf{}, inputSource{root: root, dirs: []string{root}})
			require.ErrorContains(t, err, "splunkconf: test_raw: "+tt.wantErr)
			require.Nil(t, out)
		})
	}
}

func TestMapInputsRejectsInvalidSettingsClaims(t *testing.T) {
	const stanza = "tcp:1514"
	root := t.TempDir()
	tree, err := newConf(root, []conf.Input{
		{Configuration: conf.Configuration{Stanza: conf.Stanza{Name: stanza}}},
	}, nil, zap.NewNop())
	require.NoError(t, err)
	mapperErr := errors.New("invalid receiver settings")
	for _, tt := range []struct {
		mapErr  error
		claims  map[string][]string
		name    string
		key     string
		wantErr string
	}{
		{name: "mapper error", mapErr: mapperErr, wantErr: "invalid receiver settings"},
		{name: "no claim list", key: "socket", wantErr: "one stanza claim list per instance"},
		{name: "missing instance key", claims: map[string][]string{"": {stanza}}, wantErr: "requires a stable key"},
		{name: "claims for the wrong instance", key: "socket", claims: map[string][]string{"other": {stanza}}, wantErr: "at least one stanza claim"},
		{name: "claims a stanza not in the tree", key: "socket", claims: map[string][]string{"socket": {"tcp:1515"}}, wantErr: "unknown input stanza [tcp:1515]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mapper := settingsMapper{
				Factory: receiver.NewFactory(component.MustNewType("test_raw"), func() component.Config { return &struct{}{} }),
				mapResolved: func(Conf, string, map[string]conf.Params, conf.Map, string) (map[string]component.Config, map[string][]string, error) {
					return map[string]component.Config{tt.key: &struct{}{}}, tt.claims, tt.mapErr
				},
			}
			p := &provider{inputMappers: []MappingReceiverFactory{mapper}}
			out, _, err := p.mapInputs(tree, inputSource{root: root})
			require.ErrorContains(t, err, tt.wantErr)
			require.ErrorContains(t, err, "splunkconf: test_raw:")
			if tt.mapErr != nil {
				require.ErrorIs(t, err, tt.mapErr)
			}
			require.Nil(t, out)
		})
	}
}

func TestMapInputsRejectsDuplicateReceiverIDs(t *testing.T) {
	const (
		firstStanza  = "tcp:1514"
		secondStanza = "tcp:1515"
		receiverType = "test_raw"
	)
	root := t.TempDir()
	tree, err := newConf(root, []conf.Input{
		{Configuration: conf.Configuration{Stanza: conf.Stanza{Name: firstStanza}}},
		{Configuration: conf.Configuration{Stanza: conf.Stanza{Name: secondStanza}}},
	}, nil, zap.NewNop())
	require.NoError(t, err)
	withSettings := func(typeName, key, stanzaName string) settingsMapper {
		return settingsMapper{
			Factory: receiver.NewFactory(component.MustNewType(typeName), func() component.Config { return &struct{}{} }),
			mapResolved: func(Conf, string, map[string]conf.Params, conf.Map, string) (map[string]component.Config, map[string][]string, error) {
				return map[string]component.Config{key: struct{}{}}, map[string][]string{key: {stanzaName}}, nil
			},
		}
	}
	firstID := receiverType + "/" + stableName(firstStanza)
	for _, tt := range []struct {
		name    string
		mappers []MappingReceiverFactory
		wantIDs []string
	}{
		{
			name: "same key from two settings mappers",
			mappers: []MappingReceiverFactory{
				withSettings(receiverType, firstStanza, firstStanza),
				withSettings(receiverType, firstStanza, secondStanza),
			},
		},
		{
			name: "same key from legacy and settings mappers",
			mappers: []MappingReceiverFactory{
				stub(receiverType, map[string]component.Config{firstStanza: &struct{}{}}, nil),
				withSettings(receiverType, firstStanza, secondStanza),
			},
		},
		{
			name: "different keys for the same receiver type",
			mappers: []MappingReceiverFactory{
				withSettings(receiverType, firstStanza, firstStanza),
				withSettings(receiverType, secondStanza, secondStanza),
			},
			wantIDs: []string{firstID, receiverType + "/" + stableName(secondStanza)},
		},
		{
			name: "same key for different receiver types",
			mappers: []MappingReceiverFactory{
				withSettings(receiverType, firstStanza, firstStanza),
				withSettings("test_other", firstStanza, secondStanza),
			},
			wantIDs: []string{firstID, "test_other/" + stableName(firstStanza)},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &provider{inputMappers: tt.mappers}
			out, skipped, err := p.mapInputs(tree, inputSource{root: root})
			require.Empty(t, skipped)
			if tt.wantIDs == nil {
				require.EqualError(t, err, `splunkconf: duplicate receiver ID "`+firstID+`"`)
				require.Nil(t, out)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantIDs, ids(out))
		})
	}
}

func TestMapInputsRejectsNilConfig(t *testing.T) {
	const name = "tcp:1514"
	root := t.TempDir()
	tree, err := newConf(root, []conf.Input{
		{Configuration: conf.Configuration{Stanza: conf.Stanza{Name: name}}},
	}, nil, zap.NewNop())
	require.NoError(t, err)

	var typedNil *struct{}
	for _, tt := range []struct {
		cfg  component.Config
		name string
	}{
		{name: "nil interface"},
		{name: "nil config pointer", cfg: typedNil},
	} {
		t.Run(tt.name+"/legacy", func(t *testing.T) {
			p := &provider{inputMappers: []MappingReceiverFactory{
				stub("test_raw", map[string]component.Config{name: tt.cfg}, nil),
			}}
			out, _, err := p.mapInputs(tree, inputSource{root: root})
			require.EqualError(t, err, "splunkconf: test_raw: stanza [tcp:1514]: mapper returned a nil config")
			require.Empty(t, out)
		})
		t.Run(tt.name+"/settings", func(t *testing.T) {
			mapper := settingsMapper{
				Factory: receiver.NewFactory(component.MustNewType("test_raw"), func() component.Config { return &struct{}{} }),
				mapResolved: func(Conf, string, map[string]conf.Params, conf.Map, string) (map[string]component.Config, map[string][]string, error) {
					return map[string]component.Config{"socket": tt.cfg}, map[string][]string{"socket": {name}}, nil
				},
			}
			p := &provider{inputMappers: []MappingReceiverFactory{mapper}}
			out, _, err := p.mapInputs(tree, inputSource{root: root})
			require.EqualError(t, err, `splunkconf: test_raw: input instance "socket": mapper returned a nil config`)
			require.Empty(t, out)
		})
	}
}

func TestReadBindIP(t *testing.T) {
	t.Setenv("SPLUNK_BINDIP", "127.0.0.2")
	for _, tt := range []struct {
		name   string
		launch string
		want   string
	}{
		{name: "missing launch file", want: "127.0.0.2"},
		{name: "missing launch setting", launch: "SPLUNK_HOME=/opt/splunk\n", want: "127.0.0.2"},
		{name: "launch setting in named section ignored", launch: "[unrelated]\nSPLUNK_BINDIP=127.0.0.1\n", want: "127.0.0.2"},
		{name: "launch setting overrides environment", launch: "SPLUNK_BINDIP=127.0.0.1\n", want: "127.0.0.1"},
		{name: "empty launch setting clears environment", launch: "SPLUNK_BINDIP=\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.launch != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, "splunk-launch.conf"), []byte(tt.launch), 0o600))
			}
			got, err := readBindIP(root)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
