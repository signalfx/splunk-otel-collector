// Copyright Splunk Inc.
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

//go:build linux

package main

import (
	"golang.org/x/sys/unix"

	"github.com/signalfx/splunk-otel-collector/cmd/otelcollauncher/btool"
	"github.com/signalfx/splunk-otel-collector/cmd/otelcollauncher/cli"
	"github.com/signalfx/splunk-otel-collector/cmd/otelcollauncher/health"
	"github.com/signalfx/splunk-otel-collector/cmd/otelcollauncher/lifecycle"
	"github.com/signalfx/splunk-otel-collector/cmd/otelcollauncher/supportbundle"
	"github.com/signalfx/splunk-otel-collector/internal/opampsupervisor/launcher"
)

// run replaces the launcher process with the selected child process on Linux
// so systemd tracks the collector or supervisor directly.
func run(args, env []string, paths launcher.Paths) error {
	cmd, err := launcher.PrepareCommand(args, env, paths)
	if err != nil {
		return err
	}
	return unix.Exec(cmd.Path, append([]string{cmd.Path}, cmd.Args...), cmd.Env)
}

// commandFamilies lists the otelcollauncher command families available on
// Linux. A new command family requires implementing cli.Family in its own
// package and appending its constructor here.
func commandFamilies() []cli.Family {
	return []cli.Family{lifecycle.NewLinux(), btool.New(), health.New(), supportbundle.New()}
}
