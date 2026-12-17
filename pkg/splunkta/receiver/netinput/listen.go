// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package netinput

import (
	"strings"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

const listenOnIPv6 = "listenOnIPv6"

// ListenOnIPv6Enabled reports whether UF requests an IPv6 listener. A valid
// stanza value overrides server.conf [general]; unrecognized values inherit.
func ListenOnIPv6Enabled(params conf.Params, global string) bool {
	if local := params.Get(listenOnIPv6); local != nil && strings.EqualFold(local.Value, "only") {
		return true
	}
	globalParams := conf.Params{{Name: listenOnIPv6, Value: global}}
	return params.Bool(listenOnIPv6, globalParams.Bool(listenOnIPv6, strings.EqualFold(global, "only")))
}
