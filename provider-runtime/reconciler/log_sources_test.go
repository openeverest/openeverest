// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package reconciler

import (
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func TestValidLogs(t *testing.T) {
	t.Parallel()

	spec := &oecorev1.ProviderSpec{
		ComponentTypes: map[string]oecorev1.ComponentType{
			"pxc":     {Kind: "mysql"},
			"haproxy": {Kind: "haproxy"},
			"pbm":     {Kind: "percona-backup-mongodb"},
		},
		Components: map[string]oecorev1.Component{
			"engine": {Type: "pxc"},
			"proxy":  {Type: "haproxy"},
			"backup": {Type: "pbm"},
			"hidden": {Type: "unkinded"},
		},
		Monitoring: &oecorev1.ProviderMonitoring{
			ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"pxc": {Logs: &oecorev1.MonitoringComponentLogs{
					Source: oecorev1.LogsSourceSidecar,
					Types: []oecorev1.MonitoringLogType{
						{Type: "server"},
						{Type: "audit", Sensitive: true},
					},
				}},
				"haproxy": {Metrics: oecorev1.MetricsSourceNative},
				"unkinded": {Logs: &oecorev1.MonitoringComponentLogs{
					Source: oecorev1.LogsSourceNative,
					Types:  []oecorev1.MonitoringLogType{{Type: "server"}},
				}},
			},
		},
	}
	in := &oecorev1.Instance{}
	in.Name = "orders"

	valid := oecorev1.LogStream{
		Component:      "engine",
		Kind:           "mysql",
		PodSelector:    map[string]string{controller.InstanceLabel: "orders", controller.ComponentLabel: "engine"},
		Container:      "pxc",
		Types:          []string{"server", "audit"},
		Format:         oecorev1.LogFormatText,
		MultilineStart: `^\d{4}-\d{2}-\d{2}T`,
	}
	with := func(mutate func(*oecorev1.LogStream)) oecorev1.LogStream {
		ls := *valid.DeepCopy()
		mutate(&ls)
		return ls
	}

	tests := []struct {
		name    string
		streams []oecorev1.LogStream
		want    []oecorev1.LogStream
	}{
		{
			name:    "valid stream is kept",
			streams: []oecorev1.LogStream{valid},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "empty kind is set to the declared kind of the component type",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Kind = "" })},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "kind other than the declared kind of the component type",
			streams: []oecorev1.LogStream{valid, with(func(ls *oecorev1.LogStream) { ls.Kind = "mongodb" })},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "component type declared without logs",
			streams: []oecorev1.LogStream{valid, with(func(ls *oecorev1.LogStream) { ls.Component = "proxy" })},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "undeclared component type",
			streams: []oecorev1.LogStream{valid, with(func(ls *oecorev1.LogStream) { ls.Component = "backup" })},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "component type declared without a kind",
			streams: []oecorev1.LogStream{valid, with(func(ls *oecorev1.LogStream) { ls.Component = "hidden" })},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name: "pod selector without the Instance label",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.PodSelector = map[string]string{controller.InstanceLabel: "other", controller.ComponentLabel: "engine"}
			})},
		},
		{
			name:    "no container",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Container = "" })},
		},
		{
			name:    "unsupported format",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Format = "logfmt" })},
		},
		{
			name: "undeclared log type",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Types = []string{"server", "unknown"}
			})},
		},
		{
			name: "empty log types",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Types = nil
			})},
		},
		{
			name: "repeated log type",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Types = []string{"server", "server"}
			})},
		},
		{
			name:    "container name longer than the schema allows",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Container = strings.Repeat("c", 64) })},
		},
		{
			name:    "container name as long as the schema allows",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Container = strings.Repeat("c", 63) })},
			want:    []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.Container = strings.Repeat("c", 63) })},
		},
		{
			name:    "duplicate component and container",
			streams: []oecorev1.LogStream{valid, valid},
			want:    []oecorev1.LogStream{valid},
		},
		{
			name:    "multilineStart that does not compile",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.MultilineStart = `^(\d` })},
		},
		{
			name:    "multilineStart longer than the schema allows",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) { ls.MultilineStart = "^" + strings.Repeat("a", 256) })},
		},
		{
			name: "multilineStart on a JSON stream",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Format = oecorev1.LogFormatJSON
			})},
		},
		{
			name: "JSON stream without multilineStart",
			streams: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Format, ls.MultilineStart = oecorev1.LogFormatJSON, ""
			})},
			want: []oecorev1.LogStream{with(func(ls *oecorev1.LogStream) {
				ls.Format, ls.MultilineStart = oecorev1.LogFormatJSON, ""
			})},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, validLogs(in, spec, tt.streams, logr.Discard()))
		})
	}
}
