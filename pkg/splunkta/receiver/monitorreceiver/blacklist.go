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
	"go.uber.org/zap"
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
	op := &blacklistOperator{TransformerOperator: transformer}
	for _, prefix := range c.prefixes {
		op.addPrefix(prefix)
		if canonical := resolvePrefix(prefix); canonical != prefix {
			op.addPrefix(canonical)
		}
	}
	return op, nil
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
	prefixes       []string
	foldedPrefixes []string
}

func (o *blacklistOperator) addPrefix(prefix string) {
	if pathCaseInsensitive(prefix) {
		o.foldedPrefixes = append(o.foldedPrefixes, strings.ToLower(prefix))
	} else {
		o.prefixes = append(o.prefixes, prefix)
	}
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
		resolved = o.resolveFilePath(name, resolvedPaths)
	}
	absolute, err := filepath.Abs(name)
	if err != nil || !filepath.IsAbs(resolved) {
		return false
	}
	return !o.isBlacklisted(absolute) && !o.isBlacklisted(resolved)
}

func (o *blacklistOperator) resolveFilePath(name string, resolvedPaths map[string]string) string {
	if resolved, seen := resolvedPaths[name]; seen {
		return resolved
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		o.Logger().Debug("Dropping monitor events because the file path could not be resolved",
			zap.String("path", name), zap.Error(err))
		resolved = ""
	}
	if resolvedPaths != nil {
		resolvedPaths[name] = resolved
	}
	return resolved
}

func (o *blacklistOperator) isBlacklisted(path string) bool {
	for _, prefix := range o.prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	if len(o.foldedPrefixes) > 0 {
		path = strings.ToLower(path)
		for _, prefix := range o.foldedPrefixes {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		}
	}
	return false
}
