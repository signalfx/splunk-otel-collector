// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package monitorreceiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/fileconsumer/attrs"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"go.opentelemetry.io/collector/component"
)

type blacklistConfig struct {
	helper.TransformerConfig
	prefixes []string
}

func newBlacklistOperator(prefixes []string) operator.Config {
	const name = "global-blacklist-filter"
	return operator.NewConfig(&blacklistConfig{
		TransformerConfig: helper.NewTransformerConfig(name, name),
		prefixes:          prefixes,
	})
}

func (c blacklistConfig) Build(set component.TelemetrySettings) (operator.Operator, error) {
	transformer, err := c.TransformerConfig.Build(set)
	if err != nil {
		return nil, err
	}
	prefixes := make([]string, 0, 2*len(c.prefixes))
	for _, prefix := range c.prefixes {
		prefixes = append(prefixes, pathCase(prefix))
		if canonical := resolvePrefix(prefix); canonical != prefix {
			prefixes = append(prefixes, pathCase(canonical))
		}
	}
	return &blacklistOperator{TransformerOperator: transformer, prefixes: prefixes}, nil
}

// resolvePrefix resolves even a partial filename, such as logs/private when
// the actual file is logs/private.log. The deepest existing parent is enough
// to account for paths such as the /var symlink on macOS.
func resolvePrefix(prefix string) string {
	clean := filepath.Clean(prefix)
	for path := clean; ; {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			suffix := clean[len(path):]
			canonical := filepath.Join(resolved, suffix)
			if strings.HasSuffix(prefix, string(filepath.Separator)) &&
				!strings.HasSuffix(canonical, string(filepath.Separator)) {
				canonical += string(filepath.Separator)
			}
			return canonical
		}
		parent := filepath.Dir(path)
		if path == parent || !errors.Is(err, os.ErrNotExist) {
			return prefix
		}
		path = parent
	}
}

type blacklistOperator struct {
	helper.TransformerOperator
	prefixes []string
}

func (o *blacklistOperator) Process(ctx context.Context, e *entry.Entry) error {
	if !o.allowed(e, nil) {
		return nil
	}
	return o.Write(ctx, e)
}

func (o *blacklistOperator) ProcessBatch(ctx context.Context, entries []*entry.Entry) error {
	var resolvedPaths map[string]string
	if runtime.GOOS == "windows" {
		resolvedPaths = make(map[string]string)
	}
	allowed := make([]*entry.Entry, 0, len(entries))
	for _, e := range entries {
		if o.allowed(e, resolvedPaths) {
			allowed = append(allowed, e)
		}
	}
	return o.WriteBatch(ctx, allowed)
}

func (o *blacklistOperator) allowed(e *entry.Entry, resolvedPaths map[string]string) bool {
	name, ok := e.Attributes[attrs.LogFilePath].(string)
	if !ok || name == "" {
		return false
	}
	resolved, _ := e.Attributes[attrs.LogFilePathResolved].(string)
	delete(e.Attributes, attrs.LogFilePathResolved)
	if runtime.GOOS == "windows" {
		// The upstream reader does not resolve links or junctions on Windows.
		// Resolve each candidate once per batch and reject resolution errors.
		var seen bool
		if resolved, seen = resolvedPaths[name]; !seen {
			resolved, _ = filepath.EvalSymlinks(name)
			if resolvedPaths != nil {
				resolvedPaths[name] = resolved
			}
		}
	}
	absolute, err := filepath.Abs(name)
	if err != nil || !filepath.IsAbs(resolved) {
		return false
	}
	absolute, resolved = pathCase(absolute), pathCase(resolved)
	for _, prefix := range o.prefixes {
		if strings.HasPrefix(absolute, prefix) || strings.HasPrefix(resolved, prefix) {
			return false
		}
	}
	return true
}

func pathCase(path string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}
