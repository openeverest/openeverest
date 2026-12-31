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

package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func TestRun_MetricsSourcePolicy(t *testing.T) {
	t.Parallel()

	const noEffect = "spec.monitoring.sources.metrics.policy: Always has no effect: " +
		"the provider serves no metrics for the components of this Instance"
	withPolicy := func(in *oecorev1.Instance, policy oecorev1.MonitoringSourcePolicy) *oecorev1.Instance {
		in.Spec.Monitoring = &oecorev1.InstanceMonitoringSpec{Sources: &oecorev1.InstanceMonitoringSources{
			Metrics: &oecorev1.InstanceMetricsSource{Policy: policy},
		}}
		return in
	}
	tests := []struct {
		name       string
		instance   *oecorev1.Instance
		monitoring *oecorev1.ProviderMonitoring
		wantNote   bool
	}{
		{
			name:     "OnDemand without metrics",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyOnDemand),
		},
		{
			name:     "Always on a provider without a monitoring contract",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyAlways),
			wantNote: true,
		},
		{
			name:     "Always on a component with an exporter",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyAlways),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod": {Metrics: oecorev1.MetricsSourceExporter},
			}},
		},
		{
			name:     "Always where only another component type serves metrics",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyAlways),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod": {Metrics: oecorev1.MetricsSourceNone},
				"mongos": {Metrics: oecorev1.MetricsSourceNative},
			}},
			wantNote: true,
		},
		{
			name: "Always on a component whose chosen type serves metrics",
			instance: withPolicy(
				sharded(map[string]oecorev1.ComponentSpec{"proxy": {Type: "mongos"}}),
				oecorev1.MonitoringSourcePolicyAlways,
			),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongos": {Metrics: oecorev1.MetricsSourceNative},
			}},
		},
		{
			name:     "Always without components checks every declared component",
			instance: withPolicy(&oecorev1.Instance{}, oecorev1.MonitoringSourcePolicyAlways),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod": {Metrics: oecorev1.MetricsSourceExporter},
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t)
			provider.Spec.Monitoring = tc.monitoring
			v := &recordingValidator{}

			res := Run(t.Context(), v, controller.ValidationInput{Instance: tc.instance, Provider: provider})

			require.Empty(t, res.Errors, "the policy never fails validation")
			want := []string{"from the provider"}
			if tc.wantNote {
				want = append([]string{noEffect}, want...)
			}
			assert.Equal(t, want, res.Warnings)
		})
	}
}

func TestRun_LogsSourcePolicy(t *testing.T) {
	t.Parallel()

	const noEffect = "spec.monitoring.sources.logs.policy: Always has no effect: " +
		"the provider publishes no logs for the components of this Instance"
	withPolicy := func(in *oecorev1.Instance, policy oecorev1.MonitoringSourcePolicy) *oecorev1.Instance {
		in.Spec.Monitoring = &oecorev1.InstanceMonitoringSpec{Sources: &oecorev1.InstanceMonitoringSources{
			Logs: &oecorev1.InstanceLogsSource{Policy: policy},
		}}
		return in
	}
	tests := []struct {
		name       string
		instance   *oecorev1.Instance
		monitoring *oecorev1.ProviderMonitoring
		wantNote   bool
	}{
		{
			name:     "OnDemand without logs",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyOnDemand),
		},
		{
			name:     "Always on a component that only serves metrics",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyAlways),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod": {Metrics: oecorev1.MetricsSourceNative},
			}},
			wantNote: true,
		},
		{
			name:     "Always on a component with a log tailer",
			instance: withPolicy(replicaSet(nil), oecorev1.MonitoringSourcePolicyAlways),
			monitoring: &oecorev1.ProviderMonitoring{ComponentTypes: map[string]oecorev1.MonitoringComponentType{
				"mongod": {Logs: &oecorev1.MonitoringComponentLogs{Source: oecorev1.LogsSourceSidecar}},
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t)
			provider.Spec.Monitoring = tc.monitoring
			v := &recordingValidator{}

			res := Run(t.Context(), v, controller.ValidationInput{Instance: tc.instance, Provider: provider})

			require.Empty(t, res.Errors, "the policy never fails validation")
			want := []string{"from the provider"}
			if tc.wantNote {
				want = append([]string{noEffect}, want...)
			}
			assert.Equal(t, want, res.Warnings)
		})
	}
}
