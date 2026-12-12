// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktafifo

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
)

func TestMapInputs(t *testing.T) {
	input := func(name string, params ...conf.Param) splunkconf.Input {
		parsed, err := stanza.ParseName(name)
		require.NoError(t, err)
		return splunkconf.Input{
			Input: conf.Input{
				Configuration: conf.Configuration{Stanza: conf.Stanza{Name: name, Params: params}},
			},
			Name: parsed,
		}
	}
	c := splunkconf.Conf{
		Inputs: []splunkconf.Input{
			input("fifo:///var/run/app.pipe",
				conf.Param{Name: "host", Value: "app"},
				conf.Param{Name: "source", Value: "namedpipe"},
				conf.Param{Name: "sourcetype", Value: "fixture"},
				conf.Param{Name: "index", Value: "main"},
				conf.Param{Name: "persistentQueueSize", Value: "0KB"}),
			input("fifo:/var/run/next.pipe"),
			input("monitor:///var/log/messages"),
		},
	}

	configs, err := NewFactory().MapInputs(c)
	require.NoError(t, err)
	require.Len(t, configs, 2)
	require.Equal(t, &Config{
		Path: "/var/run/app.pipe", Host: "app", Source: "namedpipe", Sourcetype: "fixture", Index: "main",
	}, configs["fifo:///var/run/app.pipe"])
	require.Equal(t, &Config{Path: "/var/run/next.pipe"}, configs["fifo:/var/run/next.pipe"])

	c.Inputs = []splunkconf.Input{
		input("fifo:///var/run/app.pipe", conf.Param{Name: "persistentQueueSize", Value: "10MB"}),
	}
	_, err = NewFactory().MapInputs(c)
	require.ErrorContains(t, err, "FIFO persistent queues are unsupported")
}

func TestValidateChecksPlatformBeforePath(t *testing.T) {
	if runtime.GOOS == "linux" {
		require.NoError(t, (&Config{Path: "/var/run/app.pipe"}).Validate())
	} else {
		for _, path := range []string{"/var/run/app.pipe", "relative.pipe"} {
			require.ErrorContains(t, (&Config{Path: path}).Validate(), "FIFO collection is supported on Linux")
		}
		return
	}
	require.ErrorContains(t, (&Config{Path: "relative.pipe"}).Validate(), "path must be absolute")
}
