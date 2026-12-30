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
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/intstr"

	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func TestValidConnections(t *testing.T) {
	t.Parallel()

	spec := &oecorev1.ProviderSpec{
		ComponentTypes: map[string]oecorev1.ComponentType{
			"mongod": {Kind: "mongodb"},
			"mongos": {Kind: "mongodb"},
			"pbm":    {Kind: "percona-backup-mongodb"},
		},
		Components: map[string]oecorev1.Component{
			"engine": {Type: "mongod"},
			"proxy":  {Type: "mongos"},
			"backup": {Type: "pbm"},
			"hidden": {Type: "unkinded"},
		},
		Monitoring: &oecorev1.ProviderMonitoring{
			ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod":   {Connection: oecorev1.ConnectionSupported},
				"mongos":   {},
				"unkinded": {Connection: oecorev1.ConnectionSupported},
			},
		},
	}
	in := &oecorev1.Instance{}
	in.Name = "orders"
	monitor := []oecorev1.MonitoringCredential{{Profile: oecorev1.CredentialProfileMonitor, SecretRef: common.SecretRef{Name: "orders-monitor"}}}

	valid := oecorev1.ConnectionEndpoint{
		Component:   "engine",
		Kind:        "mongodb",
		PodSelector: map[string]string{controller.InstanceLabel: "orders", controller.ComponentLabel: "engine"},
		Container:   "mongod",
		Port:        intstr.FromInt32(27017),
		TLS: &oecorev1.ConnectionTLS{
			CA:                         &common.CABundleSource{SecretKeyRef: &common.SecretKeyRef{Name: "orders-ssl", Key: "ca.crt"}},
			ClientCertificateSecretRef: &common.SecretRef{Name: "orders-ssl"},
		},
		Auth: &oecorev1.MetricsEndpointAuth{CredentialProfile: oecorev1.CredentialProfileMonitor},
	}
	with := func(mutate func(*oecorev1.ConnectionEndpoint)) oecorev1.ConnectionEndpoint {
		ep := *valid.DeepCopy()
		mutate(&ep)
		return ep
	}

	tests := []struct {
		name        string
		credentials []oecorev1.MonitoringCredential
		connections []oecorev1.ConnectionEndpoint
		want        []oecorev1.ConnectionEndpoint
	}{
		{
			name:        "valid endpoint is kept",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{valid},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "empty kind is set to the declared kind of the component type",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{with(func(ep *oecorev1.ConnectionEndpoint) { ep.Kind = "" })},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "kind other than the declared kind of the component type",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{valid, with(func(ep *oecorev1.ConnectionEndpoint) { ep.Kind = "mysql" })},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "component type declared without connections",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{valid, with(func(ep *oecorev1.ConnectionEndpoint) { ep.Component = "proxy" })},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "undeclared component type",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{valid, with(func(ep *oecorev1.ConnectionEndpoint) { ep.Component = "backup" })},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "component type declared without a kind",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{valid, with(func(ep *oecorev1.ConnectionEndpoint) { ep.Component = "hidden" })},
			want:        []oecorev1.ConnectionEndpoint{valid},
		},
		{
			name:        "pod selector without the Instance label",
			credentials: monitor,
			connections: []oecorev1.ConnectionEndpoint{with(func(ep *oecorev1.ConnectionEndpoint) {
				ep.PodSelector = map[string]string{controller.ComponentLabel: "engine"}
			})},
		},
		{
			name:        "unpublished credential profile",
			connections: []oecorev1.ConnectionEndpoint{valid},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, validConnections(in, spec, tt.credentials, tt.connections, logr.Discard()))
		})
	}
}

func TestValidMetricsKindIsTheDeclaredKind(t *testing.T) {
	t.Parallel()

	spec := &oecorev1.ProviderSpec{
		ComponentTypes: map[string]oecorev1.ComponentType{
			"mongod": {Kind: "mongodb"},
		},
		Components: map[string]oecorev1.Component{
			"engine": {Type: "mongod"},
			"hidden": {Type: "unkinded"},
		},
		Monitoring: &oecorev1.ProviderMonitoring{
			ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod":   {Metrics: oecorev1.MetricsSourceExporter},
				"unkinded": {Metrics: oecorev1.MetricsSourceNative},
			},
		},
	}
	in := &oecorev1.Instance{}
	in.Name = "orders"
	endpoint := func(component, kind string) oecorev1.MetricsEndpoint {
		return oecorev1.MetricsEndpoint{
			Component:   component,
			Kind:        kind,
			PodSelector: map[string]string{controller.InstanceLabel: "orders"},
			Port:        intstr.FromString("metrics"),
		}
	}

	endpoints := []oecorev1.MetricsEndpoint{
		endpoint("engine", ""),
		endpoint("engine", "mongodb"),
		endpoint("engine", "mysql"),
		endpoint("hidden", "mongodb"),
	}
	got := validMetrics(in, spec, nil, endpoints, logr.Discard())

	assert.Equal(t, []oecorev1.MetricsEndpoint{endpoint("engine", "mongodb"), endpoint("engine", "mongodb")}, got)
}
