// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunkconf

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
)

// emitted is one confmap entry: a fully-qualified component ID (type/name) and
// its serializable config map.
type emitted struct {
	cfg map[string]any
	id  string
}

// slug reduces a stanza identity to a readable, charset-safe component name
// segment. The collector's name regex allows more than this, but we reduce to
// [a-z0-9] plus single dashes so emitted YAML keys stay readable and never
// collide with the type/name separator.
func slug(raw string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// stableName derives a readable component name segment from a stanza or key.
// slug alone is not injective: distinct targets can reduce to the same readable
// string, which would collapse two stanzas onto one component ID and silently
// merge their checkpoints and receiver hashes. A short hash reduces collision
// risk while keeping the name stable across reloads, which the partial-reload
// hash key requires.
func stableName(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	h := hex.EncodeToString(sum[:])[:8]
	s := slug(raw)
	if s == "" {
		return h
	}
	return s + "-" + h
}

// newConf builds the tree handed to the mappers. It parses every enabled
// stanza's name once, so a mapper filters on an already-split kind and a
// malformed name is reported here instead of by each mapper in turn, and it
// resolves props.conf and transforms.conf per declaring app.
//
// Resolving them once across the whole configuration root instead would hand
// every receiver every app's props, which is not what a stanza resolves to:
// splunkd gives an app's inputs its own layers merged with system and nothing
// from a sibling app.
//
// A modular input resolves its scheme's app across the whole root instead, since
// that comes from whichever app's spec file declares the scheme.
func newConf(confRoot string, inputs []conf.Input, schemeDefaults map[string]conf.Input, logger *zap.Logger) (Conf, error) {
	schemeApps, err := schemeAppDirs(confRoot)
	if err != nil {
		return Conf{}, fmt.Errorf("splunkconf: read inputs.conf.spec: %w", err)
	}

	byApp := map[string][]conf.Input{}
	invalidDisabledKinds := map[string]struct{}{}
	for i := range inputs {
		input := &inputs[i].Configuration.Stanza
		disabled, invalid := input.DisabledState()
		if invalid {
			if kind := inputKindForWarning(input.Name); kind != "" {
				invalidDisabledKinds[kind] = struct{}{}
			}
		}
		if disabled {
			continue
		}
		byApp[inputs[i].AppDir] = append(byApp[inputs[i].AppDir], inputs[i])
	}
	if len(invalidDisabledKinds) > 0 {
		logger.Warn("splunkconf: disabled input stanzas due to an invalid boolean value for \"disabled\"",
			zap.Strings("kinds", sortedKeys(invalidDisabledKinds)))
	}

	// Fixed order so the emitted set, and the error naming an unmappable
	// stanza, do not depend on map iteration.
	appDirs := sortedKeys(byApp)

	systemDir := filepath.Join(confRoot, "system")
	var tree Conf
	for _, appDir := range appDirs {
		dirs := AppConfRootDirs(confRoot, appDir)
		if appDir == systemDir {
			dirs = SystemConfRootDirs(confRoot)
		}
		props, err := ReadProps(dirs)
		if err != nil {
			return Conf{}, fmt.Errorf("splunkconf: read props.conf for %s: %w", appDir, err)
		}
		transforms, err := ReadTransforms(dirs)
		if err != nil {
			return Conf{}, fmt.Errorf("splunkconf: read transforms.conf for %s: %w", appDir, err)
		}

		appInputs := byApp[appDir]
		for i := range appInputs {
			name := appInputs[i].Configuration.Stanza.Name
			parsed, err := stanza.ParseName(name)
			if err != nil {
				return Conf{}, fmt.Errorf("splunkconf: parse stanza %q: %w", name, err)
			}
			var schemeAppDir string
			if stanza.IsModularInput(name) {
				dir, declared := schemeApps[parsed.Kind]
				if declared && dir == "" {
					continue
				}
				schemeAppDir = dir
			}
			tree.Inputs = append(tree.Inputs, Input{
				Input:         appInputs[i],
				Name:          parsed,
				Props:         props,
				Transforms:    transforms,
				SchemeDefault: schemeDefaults[parsed.Kind].Configuration.Stanza.Params,
				SchemeAppDir:  schemeAppDir,
			})
		}
	}
	return tree, nil
}

// mapInputs asks every registered mapper for the instances it owns. Each mapper
// sees the whole tree and claims by stanza name. The provider derives component
// IDs from stable instance keys and rejects duplicate claims and IDs separately.
func (p *provider) mapInputs(tree Conf, source inputSource) (out []emitted, skipped []string, err error) {
	claimedBy := map[string]string{}
	for i, m := range p.inputMappers {
		if isNil(m) {
			return nil, nil, fmt.Errorf("splunkconf: input mapper %d is nil", i+1)
		}
		typeStr := m.Type().String()
		if extended, ok := m.(InputMapperWithSettings); ok {
			claimed, err := source.mapInputs(tree, extended, typeStr, claimedBy)
			if err != nil {
				return nil, nil, fmt.Errorf("splunkconf: %s: %w", typeStr, err)
			}
			out = append(out, claimed...)
			continue
		}
		instances, err := m.MapInputs(tree)
		if err != nil {
			return nil, nil, fmt.Errorf("splunkconf: %s: %w", typeStr, err)
		}
		claimed, err := claim(claimedBy, typeStr, instances)
		if err != nil {
			return nil, nil, fmt.Errorf("splunkconf: %w", err)
		}
		out = append(out, claimed...)
	}

	seenIDs := make(map[string]struct{}, len(out))
	for _, instance := range out {
		if _, duplicate := seenIDs[instance.id]; duplicate {
			return nil, nil, fmt.Errorf("splunkconf: duplicate receiver ID %q", instance.id)
		}
		seenIDs[instance.id] = struct{}{}
	}

	for i := range tree.Inputs {
		name := tree.Inputs[i].Configuration.Stanza.Name
		if _, claimed := claimedBy[name]; !claimed {
			skipped = append(skipped, name)
		}
	}
	return out, skipped, nil
}

// mapProcessors asks every registered mapper for its instances, in registration
// order, which is the order they take in the pipeline. There is no claiming: a
// processor answers to no stanza, so nothing can collide and nothing is skipped.
func (p *provider) mapProcessors(tree Conf) ([]emitted, error) {
	var out []emitted
	for _, m := range p.processorMappers {
		typeStr := m.Type().String()
		instances, err := m.MapProcessors(tree)
		if err != nil {
			return nil, fmt.Errorf("splunkconf: %s: %w", typeStr, err)
		}
		for _, name := range sortedKeys(instances) {
			marshaled, mErr := marshalConfig(instances[name])
			if mErr != nil {
				return nil, fmt.Errorf("splunkconf: %s: processor %q: %w", typeStr, name, mErr)
			}
			id := typeStr
			if name != "" {
				id = typeStr + "/" + name
			}
			out = append(out, emitted{id: id, cfg: marshaled})
		}
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// claim records the instances one mapper returned and assigns each the component
// ID the provider owns, rejecting a stanza something else already claimed.
func claim(claimedBy map[string]string, typeStr string, instances map[string]component.Config) ([]emitted, error) {
	out := make([]emitted, 0, len(instances))
	for name, cfg := range instances {
		if other, dup := claimedBy[name]; dup {
			return nil, fmt.Errorf("stanza [%s] claimed by both %s and %s", name, other, typeStr)
		}
		claimedBy[name] = typeStr

		marshaled, err := marshalConfig(cfg)
		if err != nil {
			return nil, fmt.Errorf("%s: stanza [%s]: %w", typeStr, name, err)
		}
		out = append(out, emitted{id: typeStr + "/" + stableName(name), cfg: marshaled})
	}
	return out, nil
}

// marshalConfig turns a mapper's typed Config into the serialized form a
// confmap fragment carries, which the resolver then unmarshals back into that
// same type. The round trip is what lets a mapper work in its own Config
// instead of an untyped map it could misspell a key in unnoticed.
func marshalConfig(cfg component.Config) (map[string]any, error) {
	if isNil(cfg) {
		return nil, errors.New("mapper returned a nil config")
	}
	cm := confmap.New()
	if err := cm.Marshal(cfg); err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	return cm.ToStringMap(), nil
}

// A factory or config interface can contain a nil pointer without being nil itself.
func isNil(v any) bool {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

// parseOutputs builds the output stanzas handed to the mappers, parsing every
// name once for the reason newConf does it for inputs.
func parseOutputs(merged conf.Map) ([]Output, error) {
	groups, err := conf.OutputGroups(merged)
	if err != nil {
		return nil, err
	}
	outputs := make([]Output, 0, len(groups))
	for _, g := range groups {
		name := g.Configuration.Stanza.Name
		parsed, perr := stanza.ParseOutputName(name)
		if perr != nil {
			return nil, fmt.Errorf("parse output stanza [%s]: %w", name, perr)
		}
		outputs = append(outputs, Output{Output: g, Name: parsed})
	}
	return outputs, nil
}

// mapOutputs asks every registered mapper for the instances it owns, claiming by
// stanza name the way mapInputs does. An outputs.conf with no stanzas at all is
// conf.ErrNoOutputStanzas.
func (p *provider) mapOutputs(merged conf.Map) (out []emitted, skipped []string, err error) {
	outputs, err := parseOutputs(merged)
	if err != nil {
		return nil, nil, err
	}

	claimedBy := map[string]string{}
	for _, m := range p.outputMappers {
		typeStr := m.Type().String()
		instances, mapErr := m.MapOutputs(outputs)
		if mapErr != nil {
			return nil, nil, fmt.Errorf("%s: %w", typeStr, mapErr)
		}
		claimed, claimErr := claim(claimedBy, typeStr, instances)
		if claimErr != nil {
			return nil, nil, claimErr
		}
		out = append(out, claimed...)
	}

	for _, o := range outputs {
		if _, claimed := claimedBy[o.Configuration.Stanza.Name]; !claimed {
			skipped = append(skipped, o.Configuration.Stanza.Name)
		}
	}
	return out, skipped, nil
}
