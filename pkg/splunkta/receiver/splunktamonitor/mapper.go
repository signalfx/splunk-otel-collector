// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktamonitor

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

// kind is the inputs.conf stanza kind this receiver owns. Kinds are matched
// against the spelling inputs.conf.spec defines, exactly rather than
// case-folded, since UF would not honor a spelling its spec does not define.
const kind = "monitor"

type mappingFactory struct {
	receiver.Factory
}

func (mappingFactory) MapInputs(c splunkconf.Conf) (map[string]component.Config, error) {
	configs, _, err := mapInputs(c, "")
	return configs, err
}

func (mappingFactory) InputMapperSettings(splunkconf.Conf) (inputGlobals, serverStanzas []string, bindIP bool) {
	return nil, nil, false
}

func (mappingFactory) MapInputsWithSettings(c splunkconf.Conf, root string, _ map[string]conf.Params, _ conf.Map, _ string) (map[string]component.Config, map[string][]string, error) {
	return mapInputs(c, root)
}

// mapInputs builds one config per [monitor://...] stanza.
//
// whitelist and blacklist are deliberately not modeled: the underlying receiver
// reads both straight off the stanza params, so they round-trip verbatim through
// Extra instead of being re-encoded here.
func mapInputs(c splunkconf.Conf, root string) (map[string]component.Config, map[string][]string, error) {
	out := map[string]component.Config{}
	claims := map[string][]string{}
	var blacklistPaths, blacklistStanzas []string
	for _, in := range c.Inputs {
		if in.Name.Kind != kind {
			continue
		}
		st := in.Configuration.Stanza
		claims[st.Name] = []string{st.Name}
		if len(out) == 0 {
			var err error
			blacklistPaths, blacklistStanzas, err = globalBlacklist(c, root)
			if err != nil {
				return nil, nil, err
			}
			// All monitors use the same policy. Record ownership once without
			// changing any monitor's component ID.
			claims[st.Name] = append(claims[st.Name], blacklistStanzas...)
		}
		attrs := splunkconf.StanzaAttrs(st, "CHARSET", "EVENT_BREAKER", "TRUNCATE", "blacklist_paths")
		cfg := &Config{
			Path:           in.Name.Target,
			BlacklistPaths: blacklistPaths,
			Index:          attrs.Index,
			Source:         attrs.Source,
			Sourcetype:     attrs.Sourcetype,
			Host:           attrs.Host,
			Extra:          attrs.Extra,
			Props:          in.Props,
			Transforms:     in.Transforms,
		}
		if p := st.Params.Get("EVENT_BREAKER"); p != nil {
			cfg.EventBreaker = p.Value
		}
		// A non-numeric TRUNCATE leaves the field zero, which means no limit,
		// matching what the stanza would do with an unparsable value.
		if p := st.Params.Get("TRUNCATE"); p != nil {
			if n, err := strconv.Atoi(p.Value); err == nil {
				cfg.Truncate = n
			}
		}
		out[st.Name] = cfg
	}
	return out, claims, nil
}

func globalBlacklist(c splunkconf.Conf, root string) (paths, stanzas []string, err error) {
	for _, input := range c.Inputs {
		name := input.Configuration.Stanza.Name
		raw, ok := strings.CutPrefix(name, "blacklist:")
		if !ok || raw == "" {
			continue
		}
		path, err := blacklistPath(raw, root)
		if err != nil {
			return nil, nil, err
		}
		paths = append(paths, path)
		stanzas = append(stanzas, name)
	}
	slices.Sort(paths)
	return slices.Compact(paths), stanzas, nil
}

func blacklistPath(raw, root string) (string, error) {
	var missingVariable bool
	expanded := os.Expand(raw, func(name string) string {
		var value string
		switch name {
		case "SPLUNK_ETC":
			value = root
		case "SPLUNK_HOME":
			value = os.Getenv(name)
			if value == "" && strings.EqualFold(filepath.Base(root), "etc") {
				value = filepath.Dir(root)
			}
		}
		if value == "" {
			missingVariable = true
		}
		return value
	})
	if missingVariable {
		return "", errors.New("global blacklist path contains an unresolved variable")
	}
	if !filepath.IsAbs(expanded) {
		return "", errors.New("global blacklist path must be absolute")
	}
	trailingSlash := os.IsPathSeparator(expanded[len(expanded)-1])
	clean := filepath.Clean(expanded)
	if trailingSlash && !os.IsPathSeparator(clean[len(clean)-1]) {
		clean += string(filepath.Separator)
	}
	return clean, nil
}
