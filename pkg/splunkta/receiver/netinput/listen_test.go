// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package netinput

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

func TestListenOnIPv6Enabled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params conf.Params
		global string
		want   bool
	}{
		{name: "missing settings default to IPv4"},
		{name: "server enables IPv6", global: "T", want: true},
		{name: "server enables IPv6 only", global: "only", want: true},
		{name: "unknown server setting defaults to IPv4", global: "on"},
		{name: "unknown stanza setting inherits server", params: conf.Params{{Name: listenOnIPv6, Value: "off"}}, global: "true", want: true},
		{name: "stanza disables IPv6", params: conf.Params{{Name: listenOnIPv6, Value: "f"}}, global: "yes"},
		{name: "stanza enables IPv6", params: conf.Params{{Name: listenOnIPv6, Value: "1"}}, want: true},
		{name: "stanza enables IPv6 only", params: conf.Params{{Name: listenOnIPv6, Value: "ONLY"}}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, ListenOnIPv6Enabled(tc.params, tc.global))
		})
	}
}
