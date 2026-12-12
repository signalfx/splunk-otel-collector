// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package splunktafifo translates Universal Forwarder FIFO inputs.
package splunktafifo

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
)

// TypeStr is the UF-native FIFO receiver type.
const TypeStr = "splunk_ta_fifo"

// Config carries the path and Splunk event metadata from a FIFO stanza.
type Config struct {
	Path       string `mapstructure:"path"`
	Index      string `mapstructure:"index,omitempty"`
	Source     string `mapstructure:"source,omitempty"`
	Sourcetype string `mapstructure:"sourcetype,omitempty"`
	Host       string `mapstructure:"host,omitempty"`
}

// Validate checks the path and whether the receiver is supported.
func (c *Config) Validate() error {
	if runtime.GOOS != "linux" {
		return errors.New("splunk_ta_fifo: FIFO collection is supported on Linux")
	}
	if !filepath.IsAbs(c.Path) {
		return errors.New("splunk_ta_fifo: path must be absolute")
	}
	return nil
}

var zeroQueueSize = regexp.MustCompile(`(?i)^0+(?:[KMGT]B)?$`)

func mapInputs(c splunkconf.Conf) (map[string]component.Config, error) {
	out := make(map[string]component.Config)
	for _, in := range c.Inputs {
		if in.Name.Kind != "fifo" {
			continue
		}
		stanza := in.Configuration.Stanza
		if p := stanza.Params.Get("persistentQueueSize"); p != nil && !zeroQueueSize.MatchString(strings.TrimSpace(p.Value)) {
			return nil, fmt.Errorf("[%s]: FIFO persistent queues are unsupported", stanza.Name)
		}
		attrs := splunkconf.StanzaAttrs(stanza)
		out[stanza.Name] = &Config{
			Path:       in.Name.Target,
			Index:      attrs.Index,
			Source:     attrs.Source,
			Sourcetype: attrs.Sourcetype,
			Host:       attrs.Host,
		}
	}
	return out, nil
}

// NewFactory creates a receiver that maps inputs.conf FIFO stanzas.
func NewFactory() splunkconf.MappingReceiverFactory {
	return splunkconf.NewMappingReceiver(receiver.NewFactory(
		component.MustNewType(TypeStr),
		func() component.Config { return &Config{} },
		receiver.WithLogs(createLogs, component.StabilityLevelAlpha),
	), mapInputs)
}
