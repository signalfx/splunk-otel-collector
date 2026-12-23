// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package conf handles parsing of Splunk configuration files.
package conf

import (
	"encoding/xml"

	"gopkg.in/ini.v1"
)

const (
	appName        = "tarunner"
	xmlDeclaration = `<?xml version="1.0" encoding="UTF-8"?>
`
)

// Input represents a scripted input configuration.
type Input struct {
	ServerHost    string        `xml:"server_host"`
	ServerURI     string        `xml:"server_uri"`
	SessionKey    string        `xml:"session_key"`
	CheckpointDir string        `xml:"checkpoint_dir"`
	AppDir        string        `xml:"-"`
	Configuration Configuration `xml:"configuration"`
}

// IsDisabled reports whether UF would disable the stanza.
func (s *Stanza) IsDisabled() bool {
	disabled, _ := s.DisabledState()
	return disabled
}

// DisabledState reports whether UF would disable the stanza and whether the
// value was unrecognized. UF's PropertiesMap::isDisabled uses Strlike::toBool
// with its default arguments, false for missing or empty and true for invalid.
func (s *Stanza) DisabledState() (disabled, invalid bool) {
	p := s.Params.Get("disabled")
	if p == nil || p.Value == "" {
		return false, false
	}
	disabled, ok := parseBool(p.Value)
	if !ok {
		return true, true
	}
	return disabled, false
}

// ReadInput parses a payload of input configurations and returns them.
//
// Keys written above the first stanza header land in ini's default section, and
// inputs.conf.spec makes those global, the same as [default]. Reading them under
// that name lets a literal [default] in the same file override them, which is
// the spec's "last definition in the file wins".
func ReadInput(payload []byte, appDir string) ([]Input, error) {
	f, err := ini.Load(payload)
	if err != nil {
		return nil, err
	}
	var result []Input
	for _, section := range f.Sections() {
		name := section.Name()
		if name == ini.DefaultSection {
			if len(section.Keys()) == 0 {
				continue
			}
			name = defaultStanza
		}
		i := Input{
			AppDir: appDir,
			Configuration: Configuration{
				Stanza: Stanza{
					Name:   name,
					App:    appName,
					Params: make([]Param, len(section.Keys())),
				},
			},
		}

		for keyIndex, key := range section.Keys() {
			i.Configuration.Stanza.Params[keyIndex] = Param{
				Name:  key.Name(),
				Value: key.Value(),
			}
		}

		result = append(result, i)
	}

	return MergeInputs([][]Input{result}), nil
}

// MergeInputs merges layered inputs; later layers take precedence per param key.
func MergeInputs(layers [][]Input) []Input {
	seen := make(map[string]int)
	var result []Input
	for _, layer := range layers {
		for i := range layer {
			name := layer[i].Configuration.Stanza.Name
			if idx, ok := seen[name]; ok {
				result[idx] = mergeInput(result[idx], layer[i])
			} else {
				seen[name] = len(result)
				result = append(result, layer[i])
			}
		}
	}
	return result
}

func mergeInput(base, override Input) Input {
	merged := base
	params := make(map[string]int, len(base.Configuration.Stanza.Params))
	mergedParams := append([]Param{}, base.Configuration.Stanza.Params...)
	for i, p := range mergedParams {
		params[p.Name] = i
	}
	for _, p := range override.Configuration.Stanza.Params {
		if idx, ok := params[p.Name]; ok {
			mergedParams[idx] = p
		} else {
			params[p.Name] = len(mergedParams)
			mergedParams = append(mergedParams, p)
		}
	}
	merged.Configuration.Stanza.Params = mergedParams
	return merged
}

// ToXML marshals the Input to XML format.
func (i *Input) ToXML() ([]byte, error) {
	b, err := xml.MarshalIndent(i, "", "  ") //nolint:gosec // field is part of the Splunk conf XML schema
	return append([]byte(xmlDeclaration), b...), err
}
