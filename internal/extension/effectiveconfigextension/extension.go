// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package effectiveconfigextension

import (
	"context"
	"expvar"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/extension"
	"go.opentelemetry.io/collector/extension/extensioncapabilities"
	"go.uber.org/zap"
	yaml2 "gopkg.in/yaml.v2"
)

const effectiveConfigVar = "splunk.config.effective"

var _ extensioncapabilities.ConfigSnapshotWatcher = (*effectiveConfigExtension)(nil)
var (
	publishOnce sync.Once
	active      atomic.Pointer[effectiveConfigExtension]
)

type effectiveConfigExtension struct {
	effective string
	settings  extension.Settings
	mux       sync.RWMutex
}

func (e *effectiveConfigExtension) NotifyConfigSnapshot(_ context.Context, snapshot extensioncapabilities.ConfigSnapshot) error {
	config := snapshot.Effective()
	if config == nil {
		return nil
	}

	result := config.ToStringMap()
	addOmittedTemplates(snapshot.Unexpanded(), result)
	redactPlainSecrets(result)

	y, err := yaml2.Marshal(result)
	if err != nil {
		e.settings.Logger.Warn("unable to encode effective config as yaml", zap.Error(err))
		return nil
	}
	e.mux.Lock()
	defer e.mux.Unlock()
	e.effective = string(y)

	return nil
}

func (e *effectiveConfigExtension) effectiveConfig() string {
	e.mux.RLock()
	defer e.mux.RUnlock()
	return e.effective
}

func (e *effectiveConfigExtension) Start(_ context.Context, _ component.Host) error {
	active.Store(e)
	publishOnce.Do(func() {
		expvar.Publish(effectiveConfigVar, expvar.Func(func() any {
			ext := active.Load()
			if ext == nil {
				return ""
			}
			return ext.effectiveConfig()
		}))
	})
	return nil
}

func (e *effectiveConfigExtension) Shutdown(_ context.Context) error {
	active.CompareAndSwap(e, nil)
	return nil
}

func newEffectiveConfigExtension(settings extension.Settings) *effectiveConfigExtension {
	return &effectiveConfigExtension{
		settings: settings,
	}
}
