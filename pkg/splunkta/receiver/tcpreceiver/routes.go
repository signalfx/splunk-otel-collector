// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package tcpreceiver

import (
	"context"
	"errors"
	"fmt"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/adapter"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/transformer/noop"
	"go.opentelemetry.io/collector/component"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/operator/prop"
)

type routerConfig struct {
	helper.WriterConfig
	routes []PeerConfig
}

func (c routerConfig) Build(set component.TelemetrySettings) (operator.Operator, error) {
	writer, err := c.WriterConfig.Build(set)
	if err != nil {
		return nil, err
	}
	return &routeOperator{WriterOperator: writer, routes: c.routes}, nil
}

type routeOperator struct {
	helper.WriterOperator
	routes []PeerConfig
}

func (*routeOperator) CanProcess() bool { return true }

func (o *routeOperator) Process(ctx context.Context, e *entry.Entry) error {
	peer, ok := ctx.Value(selectedPeerKey{}).(selectedPeer)
	if !ok {
		entry.Put(e)
		return errors.New("TCP event is missing its authenticated sender route")
	}
	attrs := o.routes[peer.route].Attrs
	e.AddAttribute("source", attrs.Source)
	e.AddAttribute("sourcetype", attrs.Sourcetype)
	if attrs.Index != "" {
		e.AddAttribute("index", attrs.Index)
	}
	if host := peer.host(); host != "" {
		e.AddAttribute("host", host)
	}
	return o.OutputOperators[peer.route].Process(ctx, e)
}

func (o *routeOperator) ProcessBatch(ctx context.Context, entries []*entry.Entry) error {
	var err error
	for _, e := range entries {
		err = errors.Join(err, o.Process(ctx, e))
	}
	return err
}

func listenerPipeline(routes []PeerConfig) adapter.BaseConfig {
	router := &routerConfig{
		WriterConfig: helper.NewWriterConfig("select-sender", "select-sender"),
		routes:       routes,
	}
	ops := []operator.Config{operator.NewConfig(router)}
	for i, route := range routes {
		prefix := fmt.Sprintf("sender-%d-", i)
		start := noop.NewConfigWithID(prefix + "start")
		router.OutputIDs = append(router.OutputIDs, start.ID())
		ops = append(ops, operator.NewConfig(start))

		for _, property := range route.Props {
			for _, op := range prop.CreateOperatorConfigs(property, route.Transforms) {
				op.SetID(prefix + op.ID())
				ops = append(ops, operator.NewConfig(routePropertyConfig{Builder: op, prefix: prefix}))
			}
		}
		// An empty route goes straight to the shared export metadata moves.
		if len(route.Props) == 0 {
			start.OutputIDs = []string{"end"}
		}
	}
	end := noop.NewConfigWithID("end")
	metadata := renameMetadata()
	end.OutputIDs = []string{metadata[0].ID()}
	ops = append(ops, operator.NewConfig(end))
	ops = append(ops, metadata...)
	return adapter.BaseConfig{Operators: ops}
}

// Route-local props may have the same operator IDs. Prefix each branch's
// operators and links, preserving the shared terminal operator.
type routePropertyConfig struct {
	operator.Builder
	prefix string
}

func (c routePropertyConfig) Build(set component.TelemetrySettings) (operator.Operator, error) {
	op, err := c.Builder.Build(set)
	if err != nil {
		return nil, err
	}
	ids := op.GetOutputIDs()
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id
		if id != "end" {
			out[i] = c.prefix + id
		}
	}
	op.SetOutputIDs(out)
	return op, nil
}
