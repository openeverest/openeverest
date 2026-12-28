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

package monitoring

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

// eligibilityProvider is a Provider with the given monitoring component
// types and component type kinds. Every monitoring component type is a
// component type, with no kind unless kinds names one.
func eligibilityProvider(types map[string]corev1alpha1.MonitoringComponentType, kinds map[string]string) *corev1alpha1.Provider {
	p := newProvider("example", nil, kinds, &corev1alpha1.ProviderMonitoring{ComponentTypes: types})
	for t := range types {
		if _, ok := p.Spec.ComponentTypes[t]; !ok {
			p.Spec.ComponentTypes[t] = corev1alpha1.ComponentType{}
		}
	}
	return p
}

func TestExtensionManagedEligibility(t *testing.T) {
	t.Parallel()

	const classGeneration = int64(3)
	class := func(requires monitoringv1alpha1.SourceRequirements, podMetadata bool) *monitoringv1alpha1.MonitoringClass {
		em := &monitoringv1alpha1.ExtensionManagedFulfilment{Requires: requires}
		if podMetadata {
			em.PodMetadata = &monitoringv1alpha1.PodMetadataPolicy{AnnotationPrefixes: []string{"example.com/"}}
		}
		return claimed(&monitoringv1alpha1.MonitoringClass{
			ObjectMeta: metav1.ObjectMeta{Name: "agent", Generation: classGeneration},
			Spec: monitoringv1alpha1.MonitoringClassSpec{
				ControllerName:   "example.com/agent",
				ExtensionManaged: em,
				AuthModes:        []common.AuthMode{{Name: common.AuthModeAnonymous}},
			},
		})
	}
	connections := monitoringv1alpha1.SourceRequirements{Connection: &monitoringv1alpha1.ConnectionRequirement{}}
	databases := monitoringv1alpha1.SourceRequirements{Connection: &monitoringv1alpha1.ConnectionRequirement{}, Kinds: []string{"mongodb", "postgresql"}}
	logs := monitoringv1alpha1.SourceRequirements{Logs: &monitoringv1alpha1.LogsRequirement{}}
	connectable := corev1alpha1.MonitoringComponentType{Connection: corev1alpha1.ConnectionSupported}
	annotatable := corev1alpha1.MonitoringComponentType{Connection: corev1alpha1.ConnectionSupported, PodMetadata: corev1alpha1.PodMetadataSupported}
	compatible := func(disruption monitoringv1alpha1.Disruption) monitoringv1alpha1.ProviderCompatibility {
		return monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: common.ProviderVerdict{Name: "example", Compatibility: common.CompatibilityCompatible, ClassGeneration: classGeneration}, Mode: corev1alpha1.MonitoringExecutionModeExtensionManaged, Disruption: disruption}
	}
	incompatible := func(reason, message string) monitoringv1alpha1.ProviderCompatibility {
		return monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: common.ProviderVerdict{Name: "example", Compatibility: common.CompatibilityIncompatible, Reason: reason, Message: message, ClassGeneration: classGeneration}}
	}

	tests := []struct {
		name     string
		class    *monitoringv1alpha1.MonitoringClass
		provider *corev1alpha1.Provider
		want     monitoringv1alpha1.ProviderCompatibility
	}{
		{
			name:  "no requires.kinds: a type without a kind is eligible",
			class: class(connections, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"engine": connectable},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name:  "no requires.kinds: any kind is eligible",
			class: class(connections, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable},
				map[string]string{"pxc": "mysql"},
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name:  "listed kind on one of several component types",
			class: class(databases, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable, "haproxy": connectable, "postgresql": connectable},
				map[string]string{"pxc": "mysql", "haproxy": "haproxy", "postgresql": "postgresql"},
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name:  "no component type of a listed kind",
			class: class(databases, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable, "haproxy": connectable},
				map[string]string{"pxc": "mysql", "haproxy": "haproxy"},
			),
			want: incompatible(monitoringv1alpha1.ReasonKindUnsupported,
				`no component is of a kind MonitoringClass "agent" supports (mongodb, postgresql); found haproxy, mysql`,
			),
		},
		{
			name:  "a type without a kind matches no requires.kinds",
			class: class(databases, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"engine": connectable},
				nil,
			),
			want: incompatible(monitoringv1alpha1.ReasonKindUnsupported,
				`no component is of a kind MonitoringClass "agent" supports (mongodb, postgresql); no component type declares a kind`,
			),
		},
		{
			name:  "a type of a listed kind outside the monitoring contract is not eligible",
			class: class(databases, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable},
				map[string]string{"pxc": "mysql", "mongod": "mongodb"},
			),
			want: incompatible(monitoringv1alpha1.ReasonIncompatible, `no component satisfies the requirements of MonitoringClass "agent"`),
		},
		{
			name:  "listed kind without the required connections",
			class: class(databases, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable, "postgresql": {Metrics: corev1alpha1.MetricsSourceExporter}},
				map[string]string{"pxc": "mysql", "postgresql": "postgresql"},
			),
			want: incompatible(monitoringv1alpha1.ReasonIncompatible, `no component satisfies the requirements of MonitoringClass "agent"`),
		},
		{
			name:  "pod metadata requested and rendered",
			class: class(connections, true),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"mongod": annotatable},
				map[string]string{"mongod": "mongodb"},
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
		{
			name:  "pod metadata rendered by one of several eligible component types",
			class: class(connections, true),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"mongod": annotatable, "mongos": connectable},
				map[string]string{"mongod": "mongodb", "mongos": "mongodb"},
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
		{
			name:  "pod metadata requested and not rendered",
			class: class(connections, true),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"mongod": connectable,
					"mongos": {Connection: corev1alpha1.ConnectionSupported, PodMetadata: corev1alpha1.PodMetadataNone},
				},
				map[string]string{"mongod": "mongodb", "mongos": "mongodb"},
			),
			want: incompatible(monitoringv1alpha1.ReasonPodMetadataUnsupported,
				`MonitoringClass "agent" requests pod annotations, which Provider "example" does not render into the pods of mongod, mongos (podMetadata is not Supported)`,
			),
		},
		{
			name:  "pod metadata is checked on the component types of a listed kind",
			class: class(databases, true),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": annotatable, "mongod": connectable},
				map[string]string{"pxc": "mysql", "mongod": "mongodb"},
			),
			want: incompatible(monitoringv1alpha1.ReasonPodMetadataUnsupported,
				`MonitoringClass "agent" requests pod annotations, which Provider "example" does not render into the pods of mongod (podMetadata is not Supported)`,
			),
		},
		{
			name:  "pod metadata rendered by the component type of a listed kind",
			class: class(databases, true),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": connectable, "mongod": annotatable},
				map[string]string{"pxc": "mysql", "mongod": "mongodb"},
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
		{
			name:  "logs on container streams already",
			class: class(logs, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"mongod": {Logs: &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceNative}}},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name:  "logs through a tailer sidecar roll the pods",
			class: class(logs, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"mongod": {Logs: &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceNative}},
					"pxc":    {Logs: &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceSidecar}},
				},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
		{
			name:  "a tailer sidecar does not roll the pods for a class without logs",
			class: class(connections, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pxc": {
					Logs:       &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceSidecar},
					Connection: corev1alpha1.ConnectionSupported,
				}},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name: "an optional log signal is not required for eligibility",
			class: func() *monitoringv1alpha1.MonitoringClass {
				c := class(monitoringv1alpha1.SourceRequirements{Metrics: &monitoringv1alpha1.MetricsRequirement{}}, false)
				c.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
					Metrics: &monitoringv1alpha1.MetricsSignal{},
					Logs:    &monitoringv1alpha1.LogsSignal{},
				}
				return c
			}(),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"mongod": {Metrics: corev1alpha1.MetricsSourceNative},
				},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name: "an optional log signal accounts for sidecar disruption",
			class: func() *monitoringv1alpha1.MonitoringClass {
				c := class(monitoringv1alpha1.SourceRequirements{Metrics: &monitoringv1alpha1.MetricsRequirement{}}, false)
				c.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
					Metrics: &monitoringv1alpha1.MetricsSignal{},
					Logs:    &monitoringv1alpha1.LogsSignal{},
				}
				return c
			}(),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"pxc": {
						Metrics: corev1alpha1.MetricsSourceNative,
						Logs:    &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceSidecar},
					},
				},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
		{
			name:  "logs required and not published",
			class: class(logs, false),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"pxc":     connectable,
					"haproxy": {Metrics: corev1alpha1.MetricsSourceNative},
				},
				nil,
			),
			want: incompatible(monitoringv1alpha1.ReasonIncompatible, `no component satisfies the requirements of MonitoringClass "agent"`),
		},
		{
			name: "a class with only signals needs a component offering one of them",
			class: func() *monitoringv1alpha1.MonitoringClass {
				c := class(monitoringv1alpha1.SourceRequirements{}, false)
				c.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
					Metrics: &monitoringv1alpha1.MetricsSignal{},
					Logs:    &monitoringv1alpha1.LogsSignal{},
				}
				return c
			}(),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"pbm": {}},
				nil,
			),
			want: incompatible(monitoringv1alpha1.ReasonIncompatible, `no component satisfies the requirements of MonitoringClass "agent"`),
		},
		{
			name: "a class with only signals matches a component offering one of them",
			class: func() *monitoringv1alpha1.MonitoringClass {
				c := class(monitoringv1alpha1.SourceRequirements{}, false)
				c.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
					Metrics: &monitoringv1alpha1.MetricsSignal{},
					Logs:    &monitoringv1alpha1.LogsSignal{},
				}
				return c
			}(),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{
					"pbm":    {},
					"mongod": {Logs: &corev1alpha1.MonitoringComponentLogs{Source: corev1alpha1.LogsSourceNative}},
				},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionNone),
		},
		{
			name: "a required signal counts even when signals leaves it out",
			class: func() *monitoringv1alpha1.MonitoringClass {
				c := class(monitoringv1alpha1.SourceRequirements{Metrics: &monitoringv1alpha1.MetricsRequirement{}}, false)
				c.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{Logs: &monitoringv1alpha1.LogsSignal{}}
				return c
			}(),
			provider: eligibilityProvider(
				map[string]corev1alpha1.MonitoringComponentType{"mongod": {Metrics: corev1alpha1.MetricsSourceExporter}},
				nil,
			),
			want: compatible(monitoringv1alpha1.DisruptionRollingRestart),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, providerCompatibility(tt.provider, tt.class))
		})
	}
}

// TestProviderCompatibilityWaitsForAcceptance checks that a class that fits
// a Provider is Pending until its controller accepts the current
// generation, and that one that does not fit is Incompatible either way.
func TestProviderCompatibilityWaitsForAcceptance(t *testing.T) {
	t.Parallel()

	accepted := func(status metav1.ConditionStatus, observed int64) []metav1.Condition {
		return []metav1.Condition{{
			Type: monitoringv1alpha1.MonitoringClassConditionAccepted, Status: status, ObservedGeneration: observed,
			Reason: monitoringv1alpha1.ReasonAccepted,
		}}
	}
	pending := common.ProviderVerdict{
		Name:            "percona-xtradb-cluster",
		Compatibility:   common.CompatibilityPending,
		Reason:          monitoringv1alpha1.ReasonClassNotAccepted,
		Message:         `no controller has accepted generation 2 of MonitoringClass "pmm"`,
		ClassGeneration: 2,
	}
	tests := []struct {
		name       string
		conditions []metav1.Condition
		agent      string
		want       monitoringv1alpha1.ProviderCompatibility
	}{
		{
			name:       "accepted at the current generation",
			conditions: accepted(metav1.ConditionTrue, 2),
			want: monitoringv1alpha1.ProviderCompatibility{
				ProviderVerdict: common.ProviderVerdict{Name: "percona-xtradb-cluster", Compatibility: common.CompatibilityCompatible, ClassGeneration: 2},
				Mode:            corev1alpha1.MonitoringExecutionModeProviderManaged,
				Disruption:      monitoringv1alpha1.DisruptionRollingRestart,
			},
		},
		{name: "not claimed yet", want: monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: pending}},
		{name: "accepted at an older generation", conditions: accepted(metav1.ConditionTrue, 1), want: monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: pending}},
		{name: "refused by its controller", conditions: accepted(metav1.ConditionFalse, 2), want: monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: pending}},
		{
			name:  "not claimed and does not fit",
			agent: "2.44.0",
			want: monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: common.ProviderVerdict{
				Name:            "percona-xtradb-cluster",
				Compatibility:   common.CompatibilityIncompatible,
				Reason:          monitoringv1alpha1.ReasonIncompatible,
				Message:         `MonitoringClass "pmm" agentVersion 2.44.0 is outside the range ">=3.0.0 <4.0.0" Provider "percona-xtradb-cluster" supports`,
				ClassGeneration: 2,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			class := pmmClass()
			class.Generation = 2
			class.Status.Conditions = tt.conditions
			if tt.agent != "" {
				class.Spec.ProviderManaged.AgentVersion = tt.agent
			}
			assert.Equal(t, tt.want, providerCompatibility(pxcProvider(), class))
		})
	}
}

func TestAcceptedChanged(t *testing.T) {
	t.Parallel()

	class := func(conditions ...metav1.Condition) *monitoringv1alpha1.MonitoringClass {
		return &monitoringv1alpha1.MonitoringClass{Status: monitoringv1alpha1.MonitoringClassStatus{Conditions: conditions}}
	}
	accepted := func(status metav1.ConditionStatus, observed int64, message string) metav1.Condition {
		return metav1.Condition{Type: monitoringv1alpha1.MonitoringClassConditionAccepted, Status: status, ObservedGeneration: observed, Message: message}
	}
	other := metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue}
	tests := []struct {
		name     string
		old, new *monitoringv1alpha1.MonitoringClass
		want     bool
	}{
		{name: "claimed", old: class(), new: class(accepted(metav1.ConditionTrue, 1, "")), want: true},
		{name: "refused", old: class(accepted(metav1.ConditionTrue, 1, "")), new: class(accepted(metav1.ConditionFalse, 1, "")), want: true},
		{name: "accepted a new generation", old: class(accepted(metav1.ConditionTrue, 1, "")), new: class(accepted(metav1.ConditionTrue, 2, "")), want: true},
		{name: "only the message changed", old: class(accepted(metav1.ConditionTrue, 1, "a")), new: class(accepted(metav1.ConditionTrue, 1, "b"))},
		{name: "another condition changed", old: class(accepted(metav1.ConditionTrue, 1, "")), new: class(accepted(metav1.ConditionTrue, 1, ""), other)},
		{name: "never claimed", old: class(), new: class(other)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, acceptedChanged().Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}))
		})
	}
}
