// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package netinput

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPeerPolicy(t *testing.T) {
	for _, test := range []struct {
		rules string
		peer  string
		allow bool
	}{
		{"*, !192.0.2/24", "192.0.2.6", true},
		{"!192.0.2/24, *", "192.0.2.6", false},
		{"192.0.2/24", "::ffff:192.0.2.6", true},
		{"192.0.2/24", "192.0.3.6", false},
		{"2001:db8::/32 !*", "2001:db8::6", true},
		{"!2001:db8::/32 *", "2001:db8::6", false},
		{"", "192.0.2.6", false},
		{"*", "192.0.2.6", true},
	} {
		t.Run(test.rules+" "+test.peer, func(t *testing.T) {
			policy, err := ParsePeerPolicy(test.rules)
			require.NoError(t, err)
			require.Equal(t, test.allow, policy.Allows(netip.MustParseAddr(test.peer)))
		})
	}
}

func TestPeerPolicyRejectsUnsupportedRules(t *testing.T) {
	for _, rules := range []string{"192.0.2.1/41", "*, !example.com", "!", "2001:db8::1%eth0"} {
		_, err := ParsePeerPolicy(rules)
		require.ErrorContains(t, err, "acceptFrom rule")
	}
}
