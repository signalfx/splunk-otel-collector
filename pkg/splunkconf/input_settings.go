// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunkconf

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

type inputSource struct {
	root            string
	dirs            []string
	beforeFolding   []conf.Input
	beforeFiltering []conf.Input
}

func (s inputSource) mapInputs(tree Conf, mapper InputMapperWithSettings, typeStr string, claimedBy map[string]string) ([]emitted, error) {
	globalNames, serverNames, wantsBindIP := mapper.InputMapperSettings(tree)
	globals := make(map[string]conf.Params)
	// Prefer effective values for stanzas that survive folding. Fall back to
	// the merged values for [default] and consumed modular defaults.
	for _, inputs := range [][]conf.Input{s.beforeFiltering, s.beforeFolding} {
		if len(globals) == len(globalNames) {
			break
		}
		for i := range inputs {
			stanza := inputs[i].Configuration.Stanza
			if _, found := globals[stanza.Name]; !found && slices.Contains(globalNames, stanza.Name) {
				globals[stanza.Name] = slices.Clone(stanza.Params)
			}
		}
	}
	var server conf.Map
	if len(serverNames) > 0 {
		payloads, err := readConfFiles(confFilePaths(s.dirs, "server.conf"))
		if err != nil {
			return nil, fmt.Errorf("read server.conf: %w", err)
		}
		settings, err := conf.ParseAndMergeConf(payloads)
		if err != nil {
			return nil, errors.New("cannot parse server.conf")
		}
		server = make(conf.Map)
		for _, name := range serverNames {
			if values, ok := settings[name]; ok {
				server[name] = values
			}
		}
	}
	var bindIP string
	if wantsBindIP {
		var err error
		bindIP, err = readBindIP(s.root)
		if err != nil {
			return nil, err
		}
	}
	root, err := filepath.Abs(s.root)
	if err != nil {
		return nil, err
	}
	instances, claims, err := mapper.MapInputsWithSettings(tree, root, globals, server, bindIP)
	if err != nil {
		return nil, err
	}
	if len(instances) != len(claims) {
		return nil, errors.New("an input mapper must return one stanza claim list per instance")
	}
	available := make(map[string]bool, len(tree.Inputs))
	for i := range tree.Inputs {
		available[tree.Inputs[i].Configuration.Stanza.Name] = true
	}
	out := make([]emitted, 0, len(instances))
	for _, key := range sortedKeys(instances) {
		names := claims[key]
		if key == "" || len(names) == 0 {
			return nil, errors.New("an input instance requires a stable key and at least one stanza claim")
		}
		for _, name := range names {
			if !available[name] {
				return nil, fmt.Errorf("unknown input stanza [%s] claimed by %s", name, typeStr)
			}
			if other, dup := claimedBy[name]; dup {
				return nil, fmt.Errorf("stanza [%s] claimed by both %s and %s", name, other, typeStr)
			}
			claimedBy[name] = typeStr
		}
		cfg, err := marshalConfig(instances[key])
		if err != nil {
			return nil, fmt.Errorf("input instance %q: %w", key, err)
		}
		out = append(out, emitted{id: typeStr + "/" + stableName(key), cfg: cfg})
	}
	return out, nil
}

func readBindIP(root string) (string, error) {
	// The Splunk launcher applies file settings over the inherited environment.
	// An explicitly empty file value clears the inherited bind IP.
	fallback := os.Getenv("SPLUNK_BINDIP")
	data, err := os.ReadFile(filepath.Join(root, "splunk-launch.conf"))
	if errors.Is(err, os.ErrNotExist) {
		return fallback, nil
	}
	if err != nil {
		return "", fmt.Errorf("read splunk-launch.conf: %w", err)
	}
	stanzas, err := conf.ReadInput(data, "")
	if err != nil {
		return "", errors.New("cannot parse splunk-launch.conf")
	}
	for i := range stanzas {
		stanza := stanzas[i].Configuration.Stanza
		if stanza.Name == "default" {
			if p := stanza.Params.Get("SPLUNK_BINDIP"); p != nil {
				return p.Value, nil
			}
		}
	}
	return fallback, nil
}
