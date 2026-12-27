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

package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	contractmonitoring "github.com/openeverest/openeverest/api/v2/contract/monitoring"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

const (
	monitoringTestNamespace = "team-a"
	monitoringTestUID       = "7d2f4c1e-0000-4000-8000-0000000000aa"
)

// monitoringTestContext returns a Context for in whose client also holds
// the Provider "test-provider", which declares the pmm integration.
func monitoringTestContext(t *testing.T, in *v1alpha1.Instance, objs ...client.Object) *Context {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, v1alpha1.AddToScheme(s))
	require.NoError(t, monitoringv1alpha1.AddToScheme(s))
	provider := &v1alpha1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
		Spec: v1alpha1.ProviderSpec{Monitoring: &v1alpha1.ProviderMonitoring{
			Integrations: map[string]v1alpha1.MonitoringIntegration{"pmm": {}},
		}},
	}
	// The fake client stamps the objects it is seeded with, and parallel
	// subtests may share them: seed copies.
	seeded := make([]client.Object, 0, len(objs)+1)
	for _, o := range objs {
		obj, ok := o.DeepCopyObject().(client.Object)
		require.True(t, ok, "%T is not a client.Object", o)
		seeded = append(seeded, obj)
	}
	seeded = append(seeded, provider)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(seeded...).Build()
	return NewContext(t.Context(), c, in, "test-provider")
}

// monitoredInstance returns the Instance "orders" with one destination entry
// per name, each pointing at the destination "<name>-dest".
func monitoredInstance(entries ...string) *v1alpha1.Instance {
	in := &v1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: monitoringTestNamespace, UID: monitoringTestUID}}
	if len(entries) == 0 {
		return in
	}
	in.Spec.Monitoring = &v1alpha1.InstanceMonitoringSpec{}
	for _, e := range entries {
		in.Spec.Monitoring.Destinations = append(in.Spec.Monitoring.Destinations, v1alpha1.InstanceMonitoringDestination{
			Name:           e,
			DestinationRef: common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: e + "-dest"},
		})
	}
	return in
}

// monitoringBinding returns the binding core creates for entry of "orders".
// class and mode are left unset when empty; accepted adds an Accepted
// condition for the binding's generation.
func monitoringBinding(entry string, mode v1alpha1.MonitoringExecutionMode, class string, accepted metav1.ConditionStatus) *monitoringv1alpha1.MonitoringBinding {
	b := &monitoringv1alpha1.MonitoringBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:       contractmonitoring.BindingName("orders", entry),
			Namespace:  monitoringTestNamespace,
			Generation: 3,
			Labels:     contractmonitoring.BindingLabels("orders", entry, entry+"-dest", class),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: "orders", UID: monitoringTestUID, Controller: new(true),
			}},
		},
		Spec: monitoringv1alpha1.MonitoringBindingSpec{
			InstanceRef:    common.ObjectRef{Name: "orders"},
			DestinationRef: common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: entry + "-dest"},
			ExecutionMode:  mode,
		},
	}
	if class != "" {
		b.Spec.ClassRef = &common.ObjectRef{Name: class}
	}
	if accepted != "" {
		b.Status.Conditions = []metav1.Condition{{
			Type: monitoringv1alpha1.MonitoringBindingConditionAccepted, Status: accepted,
			Reason: "Test", ObservedGeneration: 3, LastTransitionTime: metav1.Now(),
		}}
	}
	return b
}

func pmmDestination(name string) *monitoringv1alpha1.MonitoringDestination {
	return &monitoringv1alpha1.MonitoringDestination{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: monitoringTestNamespace},
		Spec:       monitoringv1alpha1.MonitoringDestinationSpec{ClassRef: common.ObjectRef{Name: "pmm"}},
	}
}

func pmmClass() *monitoringv1alpha1.MonitoringClass {
	return &monitoringv1alpha1.MonitoringClass{
		ObjectMeta: metav1.ObjectMeta{Name: "pmm"},
		Spec: monitoringv1alpha1.MonitoringClassSpec{
			ControllerName:  "openeverest.io/monitoring-pmm",
			ProviderManaged: &monitoringv1alpha1.ProviderManagedFulfilment{Integration: "pmm"},
		},
	}
}

func extensionManagedClass(name string, metrics bool) *monitoringv1alpha1.MonitoringClass {
	var requires monitoringv1alpha1.SourceRequirements
	if metrics {
		requires.Metrics = &monitoringv1alpha1.MetricsRequirement{}
	}
	return &monitoringv1alpha1.MonitoringClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: monitoringv1alpha1.MonitoringClassSpec{
			ControllerName: "openeverest.io/monitoring-" + name,
			ExtensionManaged: &monitoringv1alpha1.ExtensionManagedFulfilment{
				Requires: requires,
			},
		},
	}
}

func TestRequiredSources(t *testing.T) {
	t.Parallel()

	const (
		pm = v1alpha1.MonitoringExecutionModeProviderManaged
		em = v1alpha1.MonitoringExecutionModeExtensionManaged
	)
	namingDestination := func(b *monitoringv1alpha1.MonitoringBinding, destination string) *monitoringv1alpha1.MonitoringBinding {
		b.Spec.DestinationRef.Name = destination
		return b
	}
	tests := []struct {
		name             string
		entries          []string
		metricsPolicy    v1alpha1.MonitoringSourcePolicy
		rendered         []string
		objs             []client.Object
		wantMetrics      Requirement
		wantIntegrations map[string]Requirement
	}{
		{
			name:             "the Always metrics policy without entries",
			metricsPolicy:    v1alpha1.MonitoringSourcePolicyAlways,
			wantMetrics:      Required,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:             "the Always metrics policy wins over an unresolved entry",
			entries:          []string{"pending"},
			metricsPolicy:    v1alpha1.MonitoringSourcePolicyAlways,
			wantMetrics:      Required,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:          "the Always metrics policy with a class that does not require metrics",
			entries:       []string{"logs"},
			metricsPolicy: v1alpha1.MonitoringSourcePolicyAlways,
			objs: []client.Object{
				monitoringBinding("logs", em, "logs", metav1.ConditionTrue),
				extensionManagedClass("logs", false),
			},
			wantMetrics:      Required,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:             "the OnDemand metrics policy without entries",
			metricsPolicy:    v1alpha1.MonitoringSourcePolicyOnDemand,
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:    "a not Accepted ExtensionManaged binding whose class requires metrics",
			entries: []string{"prometheus"},
			objs: []client.Object{
				monitoringBinding("prometheus", em, "prometheus", metav1.ConditionFalse),
				extensionManagedClass("prometheus", true),
			},
			wantMetrics:      Required,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:    "a metrics requirement wins over an unresolved entry",
			entries: []string{"prometheus", "pending"},
			objs: []client.Object{
				monitoringBinding("prometheus", em, "prometheus", metav1.ConditionTrue),
				extensionManagedClass("prometheus", true),
			},
			wantMetrics:      Required,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:    "a ProviderManaged binding to render",
			entries: []string{"pmm"},
			objs: []client.Object{
				monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
				pmmDestination("pmm-dest"),
				pmmClass(),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": Required},
		},
		{
			name:    "an integration requirement wins over an unresolved entry",
			entries: []string{"pmm", "prometheus"},
			objs: []client.Object{
				monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
				pmmDestination("pmm-dest"),
				pmmClass(),
			},
			wantMetrics:      Unresolved,
			wantIntegrations: map[string]Requirement{"pmm": Required},
		},
		{
			name:    "a held ProviderManaged binding",
			entries: []string{"pmm"},
			objs: []client.Object{
				monitoringBinding("pmm", pm, "pmm", metav1.ConditionFalse),
				pmmClass(),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:    "a ProviderManaged binding whose class is missing",
			entries: []string{"pmm"},
			objs: []client.Object{
				monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
				pmmDestination("pmm-dest"),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:    "a ProviderManaged binding naming another destination than its entry",
			entries: []string{"pmm"},
			objs: []client.Object{
				namingDestination(monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue), "old-dest"),
				pmmDestination("old-dest"),
				pmmClass(),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:    "an ExtensionManaged class that does not require metrics",
			entries: []string{"logs"},
			objs: []client.Object{
				monitoringBinding("logs", em, "logs", metav1.ConditionTrue),
				extensionManagedClass("logs", false),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:             "a binding whose execution mode is not resolved yet",
			entries:          []string{"prometheus"},
			objs:             []client.Object{monitoringBinding("prometheus", "", "", metav1.ConditionFalse)},
			wantMetrics:      Unresolved,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved},
		},
		{
			name:             "an ExtensionManaged binding whose class is missing",
			entries:          []string{"prometheus"},
			objs:             []client.Object{monitoringBinding("prometheus", em, "prometheus", metav1.ConditionFalse)},
			wantMetrics:      Unresolved,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name: "bindings whose entry was removed",
			objs: []client.Object{
				monitoringBinding("prometheus", em, "prometheus", metav1.ConditionTrue),
				extensionManagedClass("prometheus", true),
				monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
				pmmDestination("pmm-dest"),
				pmmClass(),
			},
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:             "no entries",
			wantMetrics:      NotRequired,
			wantIntegrations: map[string]Requirement{"pmm": NotRequired},
		},
		{
			name:             "integrations the provider renders without declaring them",
			entries:          []string{"pending"},
			rendered:         []string{"pmm", "otel"},
			wantMetrics:      Unresolved,
			wantIntegrations: map[string]Requirement{"pmm": Unresolved, "otel": Unresolved},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := monitoredInstance(tc.entries...)
			if tc.metricsPolicy != "" {
				if in.Spec.Monitoring == nil {
					in.Spec.Monitoring = &v1alpha1.InstanceMonitoringSpec{}
				}
				in.Spec.Monitoring.Sources = &v1alpha1.InstanceMonitoringSources{
					Metrics: &v1alpha1.InstanceMetricsSource{Policy: tc.metricsPolicy},
				}
			}
			c := monitoringTestContext(t, in, tc.objs...)
			c.SetMonitoringIntegrations(tc.rendered...)

			got, err := c.RequiredSources()
			require.NoError(t, err)
			assert.Equal(t, tc.wantMetrics, got.Metrics)
			assert.Equal(t, tc.wantIntegrations, got.Integrations)
		})
	}
}

func TestRequiredSources_Logs(t *testing.T) {
	t.Parallel()

	logsClass := extensionManagedClass("loki", false)
	logsClass.Spec.ExtensionManaged.Requires.Logs = &monitoringv1alpha1.LogsRequirement{}
	metricsAndOptionalLogsClass := extensionManagedClass("grafana", true)
	metricsAndOptionalLogsClass.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
		Metrics: &monitoringv1alpha1.MetricsSignal{},
		Logs:    &monitoringv1alpha1.LogsSignal{},
	}
	requiredMetricsOutsideSignalsClass := extensionManagedClass("otel", true)
	requiredMetricsOutsideSignalsClass.Spec.ExtensionManaged.Signals = &monitoringv1alpha1.SourceSignals{
		Logs: &monitoringv1alpha1.LogsSignal{},
	}
	tests := []struct {
		name        string
		entries     []string
		logsPolicy  v1alpha1.MonitoringSourcePolicy
		objs        []client.Object
		wantLogs    Requirement
		wantMetrics Requirement
	}{
		{
			name:        "the Always logs policy without entries does not require metrics",
			logsPolicy:  v1alpha1.MonitoringSourcePolicyAlways,
			wantLogs:    Required,
			wantMetrics: NotRequired,
		},
		{
			name:        "the Always logs policy wins over an unresolved entry",
			entries:     []string{"pending"},
			logsPolicy:  v1alpha1.MonitoringSourcePolicyAlways,
			wantLogs:    Required,
			wantMetrics: Unresolved,
		},
		{
			name:    "an ExtensionManaged class that requires logs",
			entries: []string{"loki"},
			objs: []client.Object{
				monitoringBinding("loki", v1alpha1.MonitoringExecutionModeExtensionManaged, "loki", metav1.ConditionTrue),
				logsClass,
			},
			wantLogs:    Required,
			wantMetrics: NotRequired,
		},
		{
			name:    "an ExtensionManaged class that requires only metrics",
			entries: []string{"prometheus"},
			objs: []client.Object{
				monitoringBinding("prometheus", v1alpha1.MonitoringExecutionModeExtensionManaged, "prometheus", metav1.ConditionTrue),
				extensionManagedClass("prometheus", true),
			},
			wantLogs:    NotRequired,
			wantMetrics: Required,
		},
		{
			name:    "an ExtensionManaged class that uses optional logs",
			entries: []string{"grafana"},
			objs: []client.Object{
				monitoringBinding("grafana", v1alpha1.MonitoringExecutionModeExtensionManaged, "grafana", metav1.ConditionTrue),
				metricsAndOptionalLogsClass,
			},
			wantLogs:    Required,
			wantMetrics: Required,
		},
		{
			name:    "a required signal counts even when signals leaves it out",
			entries: []string{"otel"},
			objs: []client.Object{
				monitoringBinding("otel", v1alpha1.MonitoringExecutionModeExtensionManaged, "otel", metav1.ConditionTrue),
				requiredMetricsOutsideSignalsClass,
			},
			wantLogs:    Required,
			wantMetrics: Required,
		},
		{
			name:        "an unresolved entry holds the logs",
			entries:     []string{"pending"},
			wantLogs:    Unresolved,
			wantMetrics: Unresolved,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := monitoredInstance(tc.entries...)
			if tc.logsPolicy != "" {
				if in.Spec.Monitoring == nil {
					in.Spec.Monitoring = &v1alpha1.InstanceMonitoringSpec{}
				}
				in.Spec.Monitoring.Sources = &v1alpha1.InstanceMonitoringSources{
					Logs: &v1alpha1.InstanceLogsSource{Policy: tc.logsPolicy},
				}
			}
			c := monitoringTestContext(t, in, tc.objs...)

			got, err := c.RequiredSources()
			require.NoError(t, err)
			assert.Equal(t, tc.wantLogs, got.Logs)
			assert.Equal(t, tc.wantMetrics, got.Metrics)
		})
	}
}

func TestRequiredSources_ProviderMissing(t *testing.T) {
	t.Parallel()
	s := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(s))
	require.NoError(t, monitoringv1alpha1.AddToScheme(s))
	c := NewContext(t.Context(), fake.NewClientBuilder().WithScheme(s).Build(), monitoredInstance("pmm"), "test-provider")

	got, err := c.RequiredSources()
	require.Error(t, err)
	assert.True(t, got.Integrations["pmm"].Else(true), "a provider ignoring the error keeps what is live")
	assert.False(t, got.Metrics.Else(false), "and starts nothing")
}

func TestRequirementElse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		requirement Requirement
		current     bool
		want        bool
	}{
		{requirement: Required, current: false, want: true},
		{requirement: Required, current: true, want: true},
		{requirement: NotRequired, current: true, want: false},
		{requirement: NotRequired, current: false, want: false},
		{requirement: Unresolved, current: true, want: true},
		{requirement: Unresolved, current: false, want: false},
		{requirement: "", current: true, want: true},
		{requirement: "", current: false, want: false},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, tc.requirement.Else(tc.current), "%s.Else(%t)", tc.requirement, tc.current)
	}
}

func TestMonitoringBindings(t *testing.T) {
	t.Parallel()

	const pm = v1alpha1.MonitoringExecutionModeProviderManaged
	tests := []struct {
		name            string
		binding         *monitoringv1alpha1.MonitoringBinding
		objs            []client.Object
		wantApply       bool
		wantEntry       bool
		wantDestination bool
		wantClass       bool
	}{
		{
			name:            "Accepted ProviderManaged binding with destination and class",
			binding:         monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
			objs:            []client.Object{pmmDestination("pmm-dest"), pmmClass()},
			wantApply:       true,
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name: "Accepted for an older generation",
			binding: func() *monitoringv1alpha1.MonitoringBinding {
				b := monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue)
				b.Generation = 4
				return b
			}(),
			objs:            []client.Object{pmmDestination("pmm-dest"), pmmClass()},
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name:            "not Accepted",
			binding:         monitoringBinding("pmm", pm, "pmm", metav1.ConditionFalse),
			objs:            []client.Object{pmmDestination("pmm-dest"), pmmClass()},
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name:      "destination deleted",
			binding:   monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
			objs:      []client.Object{pmmClass()},
			wantEntry: true,
			wantClass: true,
		},
		{
			name:            "class deleted",
			binding:         monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue),
			objs:            []client.Object{pmmDestination("pmm-dest")},
			wantEntry:       true,
			wantDestination: true,
		},
		{
			name: "entry names another destination",
			binding: func() *monitoringv1alpha1.MonitoringBinding {
				b := monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue)
				b.Spec.DestinationRef.Name = "old-dest"
				return b
			}(),
			objs:            []client.Object{pmmDestination("old-dest"), pmmClass()},
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name: "destination kind left to the CRD default",
			binding: func() *monitoringv1alpha1.MonitoringBinding {
				b := monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue)
				b.Spec.DestinationRef.Kind = ""
				return b
			}(),
			objs:            []client.Object{pmmDestination("pmm-dest"), pmmClass()},
			wantApply:       true,
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name:            "ExtensionManaged",
			binding:         monitoringBinding("pmm", v1alpha1.MonitoringExecutionModeExtensionManaged, "pmm", metav1.ConditionTrue),
			objs:            []client.Object{pmmDestination("pmm-dest"), pmmClass()},
			wantEntry:       true,
			wantDestination: true,
			wantClass:       true,
		},
		{
			name:            "entry removed from the Instance",
			binding:         monitoringBinding("old", pm, "pmm", metav1.ConditionTrue),
			objs:            []client.Object{pmmDestination("old-dest"), pmmClass()},
			wantDestination: true,
			wantClass:       true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			other := monitoringBinding("pmm", pm, "pmm", metav1.ConditionTrue)
			other.Name, other.Labels[monitoringv1alpha1.BindingInstanceLabel] = "payments-pmm-00000000", "payments"
			c := monitoringTestContext(t, monitoredInstance("pmm"), append(tc.objs, tc.binding, other)...)

			got, err := c.MonitoringBindings()
			require.NoError(t, err)
			require.Len(t, got, 1, "only the Instance's own bindings are listed")
			rb := got[0]
			assert.Equal(t, tc.binding.Name, rb.Binding.Name)
			assert.Equal(t, tc.wantApply, rb.Apply)
			assert.Equal(t, tc.wantDestination, rb.Destination != nil)
			assert.Equal(t, tc.wantClass, rb.Class != nil)
			if tc.wantEntry {
				require.NotNil(t, rb.Entry)
				assert.Equal(t, "pmm", rb.Entry.Name)
			} else {
				assert.Nil(t, rb.Entry)
			}
			if tc.wantClass {
				assert.Equal(t, "pmm", rb.Integration())
			}
		})
	}
}

func TestMonitoringCredentials(t *testing.T) {
	t.Parallel()

	class := pmmClass()
	class.Spec.AuthModes = []common.AuthMode{
		{Name: "ServiceAccountToken", Credentials: &common.CredentialKeys{Required: []string{"token"}}},
		{Name: common.AuthModeAnonymous},
	}
	withAuth := func(auth common.Authentication) *monitoringv1alpha1.MonitoringDestination {
		dst := pmmDestination("pmm-dest")
		dst.Spec.Authentication = auth
		return dst
	}
	secret := func(data map[string][]byte) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "pmm-token", Namespace: monitoringTestNamespace}, Data: data}
	}
	tokenAuth := common.Authentication{Mode: "ServiceAccountToken", CredentialsSecretRef: &common.SecretRef{Name: "pmm-token"}}
	token := map[string][]byte{"token": []byte("glsa_token")}

	tests := []struct {
		name     string
		dst      *monitoringv1alpha1.MonitoringDestination
		objects  []client.Object
		wantMode string
		wantData map[string][]byte
		wantErr  string
	}{
		{
			name:     "Secret-backed mode",
			dst:      withAuth(tokenAuth),
			objects:  []client.Object{secret(token)},
			wantMode: "ServiceAccountToken",
			wantData: token,
		},
		{
			name:     "reserved mode has no Secret",
			dst:      withAuth(common.Authentication{Mode: common.AuthModeAnonymous}),
			wantMode: common.AuthModeAnonymous,
		},
		{
			name:    "mode the class does not define",
			dst:     withAuth(common.Authentication{Mode: "BasicAuth", CredentialsSecretRef: &common.SecretRef{Name: "pmm-token"}}),
			wantErr: `MonitoringClass "pmm" has no authentication mode "BasicAuth"`,
		},
		{
			name:    "Secret missing",
			dst:     withAuth(tokenAuth),
			wantErr: `get credentials Secret "pmm-token" of MonitoringDestination "pmm-dest"`,
		},
		{
			name:    "key the mode requires missing",
			dst:     withAuth(tokenAuth),
			objects: []client.Object{secret(map[string][]byte{"apiKey": []byte("glsa_token")})},
			wantErr: `missing key "token" required by authentication mode "ServiceAccountToken"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := monitoringTestContext(t, monitoredInstance("pmm"), tt.objects...)

			mode, data, err := c.MonitoringCredentials(ResolvedBinding{
				Binding:     monitoringBinding("pmm", v1alpha1.MonitoringExecutionModeProviderManaged, "pmm", metav1.ConditionTrue),
				Destination: tt.dst,
				Class:       class,
			})

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, mode)
			assert.Equal(t, tt.wantData, data)
		})
	}
}
