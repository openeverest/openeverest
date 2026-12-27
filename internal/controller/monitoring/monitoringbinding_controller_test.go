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
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	contractmonitoring "github.com/openeverest/openeverest/api/v2/contract/monitoring"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/controller/ssa"
)

func TestBindingReconcilerMaterialisesOneBindingPerEntry(t *testing.T) {
	t.Parallel()
	pmm := entry("pmm", "pmm-prod")
	pmm.Parameters = raw(`{"resources":{"limits":{"memory":"256Mi"}}}`)
	c := newFakeClient(t,
		pxcProvider(), pmmClass(), prometheusClass(),
		pmmDestination("pmm-prod"), newDestination("prom", "prometheus"),
		newInstance(pxcProvider(), pmm, entry("metrics", "prom")),
	)

	reconcileInstance(t, c)

	list := &monitoringv1alpha1.MonitoringBindingList{}
	require.NoError(t, c.List(t.Context(), list, client.InNamespace(testNamespace)))
	assert.Len(t, list.Items, 2)

	tests := []struct {
		entry       string
		destination string
		class       string
		mode        corev1alpha1.MonitoringExecutionMode
		parameters  string
	}{
		{entry: "pmm", destination: "pmm-prod", class: "pmm", mode: corev1alpha1.MonitoringExecutionModeProviderManaged, parameters: `{"resources":{"limits":{"memory":"256Mi"}}}`},
		{entry: "metrics", destination: "prom", class: "prometheus", mode: corev1alpha1.MonitoringExecutionModeExtensionManaged},
	}
	for _, tt := range tests {
		b := getBinding(t, c, tt.entry)
		assert.Equal(t, contractmonitoring.BindingLabels(testInstance, tt.entry, tt.destination, tt.class), b.Labels)
		assert.Equal(t, []metav1.OwnerReference{{
			APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: testInstance, UID: testUID,
			Controller: new(true), BlockOwnerDeletion: new(true),
		}}, b.OwnerReferences,
		)
		assert.Equal(t, common.ObjectRef{Name: testInstance}, b.Spec.InstanceRef)
		assert.Equal(t, common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: tt.destination}, b.Spec.DestinationRef)
		assert.Equal(t, &common.ObjectRef{Name: tt.class}, b.Spec.ClassRef)
		assert.Equal(t, tt.mode, b.Spec.ExecutionMode)
		if tt.parameters == "" {
			assert.Nil(t, b.Spec.Parameters)
		} else {
			require.NotNil(t, b.Spec.Parameters)
			assert.JSONEq(t, tt.parameters, string(b.Spec.Parameters.Raw))
		}
		accepted := findAccepted(t, b.Status.Conditions)
		assert.Equal(t, metav1.ConditionTrue, accepted.Status)
		assert.Equal(t, monitoringv1alpha1.ReasonAccepted, accepted.Reason)
		assert.Equal(t, "resolved to "+string(tt.mode), accepted.Message)
	}
}

func TestBindingReconcilerRejectsEntry(t *testing.T) {
	t.Parallel()

	otel := newDestination("otel", "otel")
	unclaimed := &monitoringv1alpha1.MonitoringClass{
		ObjectMeta: metav1.ObjectMeta{Name: "otel"},
		Spec: monitoringv1alpha1.MonitoringClassSpec{
			ControllerName:   "example.com/otel",
			ExtensionManaged: &monitoringv1alpha1.ExtensionManagedFulfilment{},
		},
	}
	staleClaim := prometheusClass()
	staleClaim.Name = "prometheus-stale"
	staleClaim.Generation = 2
	staleClaim.Status.Conditions[0].ObservedGeneration = 1
	staleDestination := newDestination("prometheus-stale", "prometheus-stale")
	badParameters := entry("pmm", "pmm-prod")
	badParameters.Parameters = raw(`{"replicas":3}`)
	sized := pmmClass()
	sized.Name = "pmm-sized"
	sized.Spec.InstanceParametersSchema.OpenAPIV3Schema.Required = []string{"resources"}
	sizedDestination := pmmDestination("pmm-sized")
	sizedDestination.Spec.ClassRef.Name = sized.Name
	twoModes := pmmClass()
	twoModes.Name = "pmm-basic"
	twoModes.Spec.AuthModes = append(twoModes.Spec.AuthModes,
		common.AuthMode{Name: "BasicAuth", Credentials: &common.CredentialKeys{Required: []string{"username", "password"}}},
	)
	basicAuthDestination := pmmDestination("pmm-basic")
	basicAuthDestination.Spec.ClassRef.Name = twoModes.Name
	basicAuthDestination.Spec.Authentication.Mode = "BasicAuth"

	tests := []struct {
		name        string
		provider    *corev1alpha1.Provider
		noProvider  bool
		objects     []client.Object
		entries     []corev1alpha1.InstanceMonitoringDestination
		check       string
		wantReason  string
		wantMessage string
		wantClass   string
	}{
		{
			name:        "destination not found",
			provider:    pxcProvider(),
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "missing")},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonDestinationNotFound,
			wantMessage: `MonitoringDestination "missing" not found`,
		},
		{
			name:        "class not found",
			provider:    pxcProvider(),
			objects:     []client.Object{newDestination("orphan", "gone")},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("metrics", "orphan")},
			check:       "metrics",
			wantReason:  monitoringv1alpha1.ReasonClassNotFound,
			wantMessage: `MonitoringClass "gone" not found`,
		},
		{
			name:        "class not claimed",
			provider:    pxcProvider(),
			objects:     []client.Object{otel, unclaimed},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("traces", "otel")},
			check:       "traces",
			wantReason:  monitoringv1alpha1.ReasonClassNotAccepted,
			wantMessage: `no controller has claimed MonitoringClass "otel"`,
			wantClass:   "otel",
		},
		{
			name:        "class claimed at an older generation",
			provider:    pxcProvider(),
			objects:     []client.Object{staleDestination, staleClaim},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("metrics", "prometheus-stale")},
			check:       "metrics",
			wantReason:  monitoringv1alpha1.ReasonClassNotAccepted,
			wantMessage: `no controller has claimed MonitoringClass "prometheus-stale"`,
			wantClass:   "prometheus-stale",
		},
		{
			name:        "provider not found",
			provider:    pxcProvider(),
			noProvider:  true,
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "pmm-prod")},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonProviderNotFound,
			wantMessage: `Provider "percona-xtradb-cluster" not found`,
			wantClass:   "pmm",
		},
		{
			name:        "parameters rejected by the instance schema",
			provider:    pxcProvider(),
			entries:     []corev1alpha1.InstanceMonitoringDestination{badParameters},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonInvalidParameters,
			wantMessage: `parameters rejected by the instanceParametersSchema of MonitoringClass "pmm": `,
			wantClass:   "pmm",
		},
		{
			name:        "no parameters although the instance schema requires one",
			provider:    pxcProvider(),
			objects:     []client.Object{sized, sizedDestination},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "pmm-sized")},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonInvalidParameters,
			wantMessage: "(root): resources is required",
			wantClass:   "pmm-sized",
		},
		{
			name:        "provider without the integration",
			provider:    kserveProvider(),
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "pmm-prod")},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonIntegrationUnsupported,
			wantMessage: `Provider "provider-kserve" does not declare integration "pmm"`,
			wantClass:   "pmm",
		},
		{
			name:        "provider does not render the destination's mode",
			provider:    pxcProvider(),
			objects:     []client.Object{twoModes, basicAuthDestination},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "pmm-basic")},
			check:       "pmm",
			wantReason:  monitoringv1alpha1.ReasonAuthModeUnsupported,
			wantMessage: `Provider "percona-xtradb-cluster" does not render authentication mode "BasicAuth" for integration "pmm"`,
			wantClass:   "pmm-basic",
		},
		{
			name:        "integration already used by another entry",
			provider:    pxcProvider(),
			objects:     []client.Object{pmmDestination("pmm-staging")},
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("pmm", "pmm-prod"), entry("pmm-staging", "pmm-staging")},
			check:       "pmm-staging",
			wantReason:  monitoringv1alpha1.ReasonIntegrationInUse,
			wantMessage: `integration "pmm" is already fulfilled by entry "pmm"`,
			wantClass:   "pmm",
		},
		{
			name:        "no component exposes metrics",
			provider:    pgProvider(),
			entries:     []corev1alpha1.InstanceMonitoringDestination{entry("metrics", "prom")},
			check:       "metrics",
			wantReason:  monitoringv1alpha1.ReasonIncompatible,
			wantMessage: `no component satisfies the requirements of MonitoringClass "prometheus"`,
			wantClass:   "prometheus",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			objs := append([]client.Object{
				pmmClass(), prometheusClass(), pmmDestination("pmm-prod"), newDestination("prom", "prometheus"),
				newInstance(tt.provider, tt.entries...),
			}, tt.objects...,
			)
			if !tt.noProvider {
				objs = append(objs, tt.provider)
			}
			c := newFakeClient(t, objs...)

			reconcileInstance(t, c)

			b := getBinding(t, c, tt.check)
			accepted := findAccepted(t, b.Status.Conditions)
			assert.Equal(t, metav1.ConditionFalse, accepted.Status)
			assert.Equal(t, tt.wantReason, accepted.Reason)
			assert.Contains(t, accepted.Message, tt.wantMessage)
			assert.Equal(t, int64(1), accepted.ObservedGeneration)
			assert.Empty(t, b.Spec.ExecutionMode)
			if tt.wantClass == "" {
				assert.Nil(t, b.Spec.ClassRef)
				assert.NotContains(t, b.Labels, monitoringv1alpha1.BindingClassLabel)
			} else {
				assert.Equal(t, &common.ObjectRef{Name: tt.wantClass}, b.Spec.ClassRef)
				assert.Equal(t, tt.wantClass, b.Labels[monitoringv1alpha1.BindingClassLabel])
			}
		})
	}
}

func TestBindingReconcilerSelectsMode(t *testing.T) {
	t.Parallel()

	oldAgent := pmmClass()
	oldAgent.Spec.ProviderManaged.AgentVersion = "2.44.0"
	withoutPodMetadata := psmdbProvider()
	mongod := withoutPodMetadata.Spec.Monitoring.ComponentTypes["mongod"]
	mongod.PodMetadata = corev1alpha1.PodMetadataNone
	withoutPodMetadata.Spec.Monitoring.ComponentTypes["mongod"] = mongod

	tests := []struct {
		name        string
		provider    *corev1alpha1.Provider
		class       *monitoringv1alpha1.MonitoringClass
		destination *monitoringv1alpha1.MonitoringDestination
		entry       corev1alpha1.InstanceMonitoringDestination
		wantMode    corev1alpha1.MonitoringExecutionMode
		wantReason  string
		wantMessage string
	}{
		{
			name:        "ProviderManaged is preferred",
			provider:    pxcProvider(),
			class:       hybridPMMClass(),
			destination: pmmDestination("pmm-prod"),
			entry:       entry("pmm", "pmm-prod"),
			wantMode:    corev1alpha1.MonitoringExecutionModeProviderManaged,
		},
		{
			name:        "ExtensionManaged when the provider lacks the integration",
			provider:    kserveProvider(),
			class:       hybridPMMClass(),
			destination: pmmDestination("pmm-prod"),
			entry:       entry("pmm", "pmm-prod"),
			wantMode:    corev1alpha1.MonitoringExecutionModeExtensionManaged,
		},
		{
			name:        "agent version outside the provider's range",
			provider:    pxcProvider(),
			class:       oldAgent,
			destination: pmmDestination("pmm-prod"),
			entry:       entry("pmm", "pmm-prod"),
			wantReason:  monitoringv1alpha1.ReasonIncompatible,
			wantMessage: `MonitoringClass "pmm" agentVersion 2.44.0 is outside the range ">=3.0.0 <4.0.0" Provider "percona-xtradb-cluster" supports`,
		},
		{
			name:        "ExtensionManaged for a component of a listed kind rendering pod annotations",
			provider:    psmdbProvider(),
			class:       annotationDiscoveryClass(),
			destination: newDestination("coroot", "coroot"),
			entry:       entry("apm", "coroot"),
			wantMode:    corev1alpha1.MonitoringExecutionModeExtensionManaged,
		},
		{
			name:        "no component of a kind the class lists",
			provider:    pxcProvider(),
			class:       annotationDiscoveryClass(),
			destination: newDestination("coroot", "coroot"),
			entry:       entry("apm", "coroot"),
			wantReason:  monitoringv1alpha1.ReasonKindUnsupported,
			wantMessage: `no component is of a kind MonitoringClass "coroot" supports (mongodb, postgresql); found haproxy, mysql`,
		},
		{
			name:        "no eligible component renders the requested pod annotations",
			provider:    withoutPodMetadata,
			class:       annotationDiscoveryClass(),
			destination: newDestination("coroot", "coroot"),
			entry:       entry("apm", "coroot"),
			wantReason:  monitoringv1alpha1.ReasonPodMetadataUnsupported,
			wantMessage: `MonitoringClass "coroot" requests pod annotations, which Provider "percona-server-mongodb" does not render into the pods of mongod (podMetadata is not Supported)`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newFakeClient(t, tt.provider, tt.class, tt.destination, newInstance(tt.provider, tt.entry))

			reconcileInstance(t, c)

			b := getBinding(t, c, tt.entry.Name)
			assert.Equal(t, tt.wantMode, b.Spec.ExecutionMode)
			accepted := findAccepted(t, b.Status.Conditions)
			if tt.wantReason == "" {
				assert.Equal(t, metav1.ConditionTrue, accepted.Status)
				return
			}
			assert.Equal(t, metav1.ConditionFalse, accepted.Status)
			assert.Equal(t, tt.wantReason, accepted.Reason)
			assert.Equal(t, tt.wantMessage, accepted.Message)
		})
	}
}

func TestBindingReconcilerNeverChangesModeOnItsOwn(t *testing.T) {
	t.Parallel()

	t.Run("a better mode becoming available", func(t *testing.T) {
		t.Parallel()
		provider := pxcProvider()
		provider.Spec.Monitoring.Integrations = nil
		c := newFakeClient(t, provider, hybridPMMClass(), pmmDestination("pmm-prod"), newInstance(provider, entry("pmm", "pmm-prod")))
		reconcileInstance(t, c)
		require.Equal(t, corev1alpha1.MonitoringExecutionModeExtensionManaged, getBinding(t, c, "pmm").Spec.ExecutionMode)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(provider), provider))
		provider.Spec.Monitoring.Integrations = pmmIntegration()
		require.NoError(t, c.Update(t.Context(), provider))
		reconcileInstance(t, c)

		b := getBinding(t, c, "pmm")
		assert.Equal(t, corev1alpha1.MonitoringExecutionModeExtensionManaged, b.Spec.ExecutionMode)
		assert.Equal(t, metav1.ConditionTrue, findAccepted(t, b.Status.Conditions).Status)
	})

	t.Run("the recorded mode becoming infeasible", func(t *testing.T) {
		t.Parallel()
		provider := pxcProvider()
		c := newFakeClient(t, provider, hybridPMMClass(), pmmDestination("pmm-prod"), newInstance(provider, entry("pmm", "pmm-prod")))
		reconcileInstance(t, c)
		require.Equal(t, corev1alpha1.MonitoringExecutionModeProviderManaged, getBinding(t, c, "pmm").Spec.ExecutionMode)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(provider), provider))
		provider.Spec.Monitoring.Integrations = nil
		require.NoError(t, c.Update(t.Context(), provider))
		reconcileInstance(t, c)

		b := getBinding(t, c, "pmm")
		assert.Equal(t, corev1alpha1.MonitoringExecutionModeProviderManaged, b.Spec.ExecutionMode)
		accepted := findAccepted(t, b.Status.Conditions)
		assert.Equal(t, metav1.ConditionFalse, accepted.Status)
		assert.Equal(t, monitoringv1alpha1.ReasonIntegrationUnsupported, accepted.Reason)
		assert.Equal(t, `Provider "percona-xtradb-cluster" does not declare integration "pmm"`, accepted.Message)
	})

	t.Run("destination recreated with another class", func(t *testing.T) {
		t.Parallel()
		c := newFakeClient(t, pxcProvider(), prometheusClass(), victoriaMetricsClass(),
			newDestination("scrape", "prometheus"), newInstance(pxcProvider(), entry("metrics", "scrape")),
		)
		reconcileInstance(t, c)

		require.NoError(t, c.Delete(t.Context(), newDestination("scrape", "prometheus")))
		require.NoError(t, c.Create(t.Context(), newDestination("scrape", "victoriametrics")))
		reconcileInstance(t, c)

		b := getBinding(t, c, "metrics")
		assert.Equal(t, corev1alpha1.MonitoringExecutionModeExtensionManaged, b.Spec.ExecutionMode)
		assert.Equal(t, &common.ObjectRef{Name: "prometheus"}, b.Spec.ClassRef)
		assert.Equal(t, "prometheus", b.Labels[monitoringv1alpha1.BindingClassLabel])
		accepted := findAccepted(t, b.Status.Conditions)
		assert.Equal(t, metav1.ConditionFalse, accepted.Status)
		assert.Equal(t, monitoringv1alpha1.ReasonIncompatible, accepted.Reason)
		assert.Equal(t, `binding was created for MonitoringClass "prometheus" but MonitoringDestination "scrape" now references "victoriametrics"`, accepted.Message)
	})
}

func TestBindingReconcilerRecreatesBindingForChangedEntry(t *testing.T) {
	t.Parallel()

	t.Run("entry pointed at another destination", func(t *testing.T) {
		t.Parallel()
		c := newFakeClient(t, pxcProvider(), prometheusClass(), victoriaMetricsClass(),
			newDestination("prom", "prometheus"), newDestination("vm", "victoriametrics"),
			newInstance(pxcProvider(), entry("metrics", "prom")),
		)
		reconcileInstance(t, c)

		updateInstance(t, c, func(in *corev1alpha1.Instance) {
			in.Spec.Monitoring.Destinations[0].DestinationRef.Name = "vm"
		})
		reconcileInstance(t, c)

		b := getBinding(t, c, "metrics")
		assert.Equal(t, common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: "vm"}, b.Spec.DestinationRef)
		assert.Equal(t, &common.ObjectRef{Name: "victoriametrics"}, b.Spec.ClassRef)
		assert.Equal(t, contractmonitoring.BindingLabels(testInstance, "metrics", "vm", "victoriametrics"), b.Labels)
		assert.Equal(t, metav1.ConditionTrue, findAccepted(t, b.Status.Conditions).Status)
	})
}

func TestBindingReconcilerKeepsIntegrationWithItsExistingBinding(t *testing.T) {
	t.Parallel()
	c := newFakeClient(t, pxcProvider(), pmmClass(), pmmDestination("pmm-prod"), pmmDestination("pmm-staging"),
		newInstance(pxcProvider(), entry("pmm", "pmm-prod")),
	)
	reconcileInstance(t, c)

	updateInstance(t, c, func(in *corev1alpha1.Instance) {
		in.Spec.Monitoring.Destinations = append([]corev1alpha1.InstanceMonitoringDestination{entry("staging", "pmm-staging")},
			in.Spec.Monitoring.Destinations...,
		)
	})
	reconcileInstance(t, c)

	kept := getBinding(t, c, "pmm")
	assert.Equal(t, corev1alpha1.MonitoringExecutionModeProviderManaged, kept.Spec.ExecutionMode)
	assert.Equal(t, metav1.ConditionTrue, findAccepted(t, kept.Status.Conditions).Status)
	added := findAccepted(t, getBinding(t, c, "staging").Status.Conditions)
	assert.Equal(t, monitoringv1alpha1.ReasonIntegrationInUse, added.Reason)
	assert.Equal(t, `integration "pmm" is already fulfilled by entry "pmm"`, added.Message)
}

func TestBindingReconcilerHeldBindingKeepsItsIntegration(t *testing.T) {
	t.Parallel()
	c := newFakeClient(t, pxcProvider(), pmmClass(), pmmDestination("pmm-prod"), pmmDestination("pmm-staging"),
		newInstance(pxcProvider(), entry("pmm", "pmm-prod")),
	)
	reconcileInstance(t, c)

	require.NoError(t, c.Delete(t.Context(), pmmDestination("pmm-prod")))
	updateInstance(t, c, func(in *corev1alpha1.Instance) {
		in.Spec.Monitoring.Destinations = append(in.Spec.Monitoring.Destinations, entry("staging", "pmm-staging"))
	})
	reconcileInstance(t, c)

	held := getBinding(t, c, "pmm")
	assert.Equal(t, corev1alpha1.MonitoringExecutionModeProviderManaged, held.Spec.ExecutionMode)
	assert.Equal(t, monitoringv1alpha1.ReasonDestinationNotFound, findAccepted(t, held.Status.Conditions).Reason)
	added := getBinding(t, c, "staging")
	assert.Empty(t, added.Spec.ExecutionMode)
	accepted := findAccepted(t, added.Status.Conditions)
	assert.Equal(t, metav1.ConditionFalse, accepted.Status)
	assert.Equal(t, monitoringv1alpha1.ReasonIntegrationInUse, accepted.Reason)
	assert.Equal(t, `integration "pmm" is already fulfilled by entry "pmm"`, accepted.Message)
}

func TestBindingReconcilerResolvesOnceDestinationAppears(t *testing.T) {
	t.Parallel()
	c := newFakeClient(t, pxcProvider(), prometheusClass(), newInstance(pxcProvider(), entry("metrics", "prom")))
	reconcileInstance(t, c)
	pending := getBinding(t, c, "metrics")
	require.Equal(t, monitoringv1alpha1.ReasonDestinationNotFound, findAccepted(t, pending.Status.Conditions).Reason)
	require.Nil(t, pending.Spec.ClassRef)
	require.Empty(t, pending.Spec.ExecutionMode)

	require.NoError(t, c.Create(t.Context(), newDestination("prom", "prometheus")))
	reconcileInstance(t, c)

	b := getBinding(t, c, "metrics")
	assert.Equal(t, &common.ObjectRef{Name: "prometheus"}, b.Spec.ClassRef)
	assert.Equal(t, corev1alpha1.MonitoringExecutionModeExtensionManaged, b.Spec.ExecutionMode)
	assert.Equal(t, contractmonitoring.BindingLabels(testInstance, "metrics", "prom", "prometheus"), b.Labels)
	accepted := findAccepted(t, b.Status.Conditions)
	assert.Equal(t, metav1.ConditionTrue, accepted.Status)
	assert.Equal(t, monitoringv1alpha1.ReasonAccepted, accepted.Reason)
	assert.Equal(t, int64(2), accepted.ObservedGeneration)
}

func TestBindingReconcilerLeavesUnchangedBindingsAlone(t *testing.T) {
	t.Parallel()
	c := newFakeClient(t, pxcProvider(), prometheusClass(), newDestination("prom", "prometheus"),
		newInstance(pxcProvider(), entry("metrics", "prom")),
	)
	reconcileInstance(t, c)
	before := getBinding(t, c, "metrics")

	reconcileInstance(t, c)

	assert.Equal(t, before.ResourceVersion, getBinding(t, c, "metrics").ResourceVersion)
}

func TestBindingReconcilerEnqueuesInstances(t *testing.T) {
	t.Parallel()
	instance := func(namespace, name string, provider *corev1alpha1.Provider, entries ...corev1alpha1.InstanceMonitoringDestination) *corev1alpha1.Instance {
		in := newInstance(provider, entries...)
		in.Namespace, in.Name = namespace, name
		return in
	}
	teamB := newDestination("prom", "prometheus")
	teamB.Namespace = "team-b"
	idle := instance(testNamespace, "idle", pxcProvider())
	idle.Spec.Monitoring = nil
	r := &BindingReconciler{Client: newFakeClient(t,
		newDestination("prom", "prometheus"), pmmDestination("pmm-prod"), teamB,
		instance(testNamespace, "orders", pxcProvider(), entry("metrics", "prom")),
		instance(testNamespace, "billing", pxcProvider(), entry("pmm", "pmm-prod")),
		instance("team-b", "orders", psmdbProvider(), entry("metrics", "prom")),
		idle,
	)}
	request := func(namespace, name string) reconcile.Request {
		return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}}
	}

	tests := []struct {
		name   string
		mapper handler.MapFunc
		obj    client.Object
		want   []reconcile.Request
	}{
		{
			name:   "class: Instances sending to its destinations in every namespace",
			mapper: r.enqueueInstancesForClass,
			obj:    prometheusClass(),
			want:   []reconcile.Request{request(testNamespace, "orders"), request("team-b", "orders")},
		},
		{
			name:   "class: only Instances sending to its own destinations",
			mapper: r.enqueueInstancesForClass,
			obj:    pmmClass(),
			want:   []reconcile.Request{request(testNamespace, "billing")},
		},
		{
			name:   "provider: its Instances that have monitoring entries",
			mapper: r.enqueueInstancesForProvider,
			obj:    pxcProvider(),
			want:   []reconcile.Request{request(testNamespace, "orders"), request(testNamespace, "billing")},
		},
		{
			name:   "provider: no Instances",
			mapper: r.enqueueInstancesForProvider,
			obj:    kserveProvider(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.ElementsMatch(t, tt.want, tt.mapper(t.Context(), tt.obj))
		})
	}
}

func TestBindingReconcilerFollowsEntryParameters(t *testing.T) {
	t.Parallel()
	pmm := entry("pmm", "pmm-prod")
	pmm.Parameters = raw(`{"resources":{"limits":{"memory":"512Mi"}}}`)
	existing := &monitoringv1alpha1.MonitoringBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:       contractmonitoring.BindingName(testInstance, "pmm"),
			Namespace:  testNamespace,
			Generation: 3,
			Labels:     contractmonitoring.BindingLabels(testInstance, "pmm", "pmm-prod", "pmm"),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: testInstance, UID: testUID, Controller: new(true),
			}},
		},
		Spec: monitoringv1alpha1.MonitoringBindingSpec{
			InstanceRef:    common.ObjectRef{Name: testInstance},
			DestinationRef: common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: "pmm-prod"},
			ClassRef:       &common.ObjectRef{Name: "pmm"},
			ExecutionMode:  corev1alpha1.MonitoringExecutionModeProviderManaged,
			Parameters:     raw(`{"resources":{"limits":{"memory":"256Mi"}}}`),
		},
	}
	c := newFakeClient(t, pxcProvider(), pmmClass(), pmmDestination("pmm-prod"), newInstance(pxcProvider(), pmm), existing)

	reconcileInstance(t, c)

	b := getBinding(t, c, "pmm")
	require.NotNil(t, b.Spec.Parameters)
	assert.JSONEq(t, `{"resources":{"limits":{"memory":"512Mi"}}}`, string(b.Spec.Parameters.Raw))
	accepted := findAccepted(t, b.Status.Conditions)
	assert.Equal(t, metav1.ConditionTrue, accepted.Status)
	assert.Equal(t, int64(4), accepted.ObservedGeneration)
}

func TestBindingReconcilerDeletesStaleBindings(t *testing.T) {
	t.Parallel()
	foreign := &monitoringv1alpha1.MonitoringBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orders-handmade",
			Namespace: testNamespace,
			Labels:    contractmonitoring.BindingLabels(testInstance, "handmade", "prom", "prometheus"),
		},
	}
	c := newFakeClient(t, pxcProvider(), pmmClass(), prometheusClass(), pmmDestination("pmm-prod"), newDestination("prom", "prometheus"),
		newInstance(pxcProvider(), entry("pmm", "pmm-prod"), entry("metrics", "prom")), foreign,
	)
	reconcileInstance(t, c)

	updateInstance(t, c, func(in *corev1alpha1.Instance) {
		in.Spec.Monitoring.Destinations = in.Spec.Monitoring.Destinations[:1]
	})
	reconcileInstance(t, c)

	list := &monitoringv1alpha1.MonitoringBindingList{}
	require.NoError(t, c.List(t.Context(), list, client.InNamespace(testNamespace)))
	names := make([]string, 0, len(list.Items))
	for _, b := range list.Items {
		names = append(names, b.Name)
	}
	assert.ElementsMatch(t, []string{contractmonitoring.BindingName(testInstance, "pmm"), "orders-handmade"}, names)
}

func TestBindingReconcilerWritesReady(t *testing.T) {
	t.Parallel()
	// The destination's Ready message can name Secrets and carry backend
	// errors; the binding quotes only its reason.
	const probeMessage = `GET https://pmm.example.com/v1/server/version: 401, Secret "pmm-prod-credentials"`
	type want struct {
		status  metav1.ConditionStatus
		reason  monitoringv1alpha1.BindingReadyReason
		message string
	}
	tests := []struct {
		name string
		// configured is the executor's report, none when empty.
		configured monitoringv1alpha1.ConfiguredReason
		// destination is the destination's Ready reason, none when empty.
		destination monitoringv1alpha1.ReadyReason
		want        want
	}{
		{
			name:        "configured and the destination is ready",
			configured:  monitoringv1alpha1.ReasonAgentTLSNotVerified,
			destination: monitoringv1alpha1.ReasonReady,
			want:        want{metav1.ConditionTrue, monitoringv1alpha1.ReasonBindingReady, `Configured, and MonitoringDestination "pmm-prod" is Ready`},
		},
		{
			name:        "configured but the destination rejects the credentials",
			configured:  monitoringv1alpha1.ReasonAgentTLSNotVerified,
			destination: monitoringv1alpha1.ReasonUnauthorized,
			want:        want{metav1.ConditionFalse, monitoringv1alpha1.ReasonDestinationNotReady, `MonitoringDestination "pmm-prod" is not Ready (Unauthorized)`},
		},
		{
			name:        "not configured",
			configured:  monitoringv1alpha1.ReasonRenderFailed,
			destination: monitoringv1alpha1.ReasonReady,
			want:        want{metav1.ConditionFalse, monitoringv1alpha1.ReasonBindingNotConfigured, "Binding is not Configured (RenderFailed)"},
		},
		{
			name:        "the executor has not reported",
			destination: monitoringv1alpha1.ReasonReady,
			want:        want{metav1.ConditionUnknown, monitoringv1alpha1.ReasonBindingReadyPending, "Waiting for the binding to be Configured"},
		},
		{
			name:       "the destination has not been probed",
			configured: monitoringv1alpha1.ReasonConfigured,
			want:       want{metav1.ConditionUnknown, monitoringv1alpha1.ReasonBindingReadyPending, `Waiting for MonitoringDestination "pmm-prod" to report Ready`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dst := pmmDestination("pmm-prod")
			if tt.destination != "" {
				dst.Status.Conditions = []metav1.Condition{{
					Type: monitoringv1alpha1.MonitoringDestinationConditionReady, Status: tt.destination.Status(), Reason: string(tt.destination),
					Message: probeMessage, ObservedGeneration: dst.Generation, LastTransitionTime: metav1.Now(),
				}}
			}
			c := newFakeClient(t, pxcProvider(), pmmClass(), dst, newInstance(pxcProvider(), entry("pmm", "pmm-prod")))
			reconcileInstance(t, c)
			if tt.configured != "" {
				reportConfigured(t, c, "pmm", tt.configured)
				reconcileInstance(t, c)
			}

			b := getBinding(t, c, "pmm")
			ready := meta.FindStatusCondition(b.Status.Conditions, monitoringv1alpha1.MonitoringBindingConditionReady)
			require.NotNil(t, ready)
			assert.Equal(t, tt.want, want{ready.Status, monitoringv1alpha1.BindingReadyReason(ready.Reason), ready.Message})
			assert.Equal(t, b.Generation, ready.ObservedGeneration)
			accepted := findAccepted(t, b.Status.Conditions)
			assert.Equal(t, metav1.ConditionTrue, accepted.Status, "writing Ready leaves Accepted alone")
		})
	}
}

func TestBindingReconcilerFollowsDestinationReadiness(t *testing.T) {
	t.Parallel()
	dst := pmmDestination("pmm-prod")
	dst.Status.Conditions = []metav1.Condition{{
		Type: monitoringv1alpha1.MonitoringDestinationConditionReady, Status: metav1.ConditionTrue, Reason: string(monitoringv1alpha1.ReasonReady),
		ObservedGeneration: dst.Generation, LastTransitionTime: metav1.Now(),
	}}
	c := newFakeClient(t, pxcProvider(), pmmClass(), dst, newInstance(pxcProvider(), entry("pmm", "pmm-prod")))
	reconcileInstance(t, c)
	reportConfigured(t, c, "pmm", monitoringv1alpha1.ReasonConfigured)
	reconcileInstance(t, c)
	require.Equal(t, metav1.ConditionTrue,
		meta.FindStatusCondition(getBinding(t, c, "pmm").Status.Conditions, monitoringv1alpha1.MonitoringBindingConditionReady).Status,
	)

	// The token is revoked: the class controller's probe is rejected.
	stored := &monitoringv1alpha1.MonitoringDestination{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "pmm-prod"}, stored))
	require.NoError(t, ssa.ApplyCondition(t.Context(), c, stored, stored.Status.Conditions, "openeverest.io/monitoring-pmm",
		ssa.NewCondition(stored, monitoringv1alpha1.MonitoringDestinationConditionReady, metav1.ConditionFalse,
			string(monitoringv1alpha1.ReasonUnauthorized), "401",
		),
	))
	reconcileInstance(t, c)

	b := getBinding(t, c, "pmm")
	ready := meta.FindStatusCondition(b.Status.Conditions, monitoringv1alpha1.MonitoringBindingConditionReady)
	require.NotNil(t, ready)
	assert.Equal(t, metav1.ConditionFalse, ready.Status)
	assert.Equal(t, string(monitoringv1alpha1.ReasonDestinationNotReady), ready.Reason)
	configured := meta.FindStatusCondition(b.Status.Conditions, monitoringv1alpha1.MonitoringBindingConditionConfigured)
	require.NotNil(t, configured)
	assert.Equal(t, metav1.ConditionTrue, configured.Status, "Configured still means the configuration was handed over")
}

func TestBindingConfiguredChanged(t *testing.T) {
	t.Parallel()
	binding := func(conditions ...metav1.Condition) *monitoringv1alpha1.MonitoringBinding {
		return &monitoringv1alpha1.MonitoringBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "orders-pmm", Namespace: testNamespace, Generation: 2},
			Status:     monitoringv1alpha1.MonitoringBindingStatus{Conditions: conditions},
		}
	}
	cond := func(condType string, status metav1.ConditionStatus, reason, message string, observedGeneration int64) metav1.Condition {
		return metav1.Condition{Type: condType, Status: status, Reason: reason, Message: message, ObservedGeneration: observedGeneration}
	}
	const configuredType = monitoringv1alpha1.MonitoringBindingConditionConfigured
	configured := cond(configuredType, metav1.ConditionTrue, "Configured", "Rendered by provider x", 2)
	ready := cond(monitoringv1alpha1.MonitoringBindingConditionReady, metav1.ConditionTrue, "Ready", "", 2)

	tests := []struct {
		name     string
		old, new *monitoringv1alpha1.MonitoringBinding
		want     bool
	}{
		{name: "the executor reports for the first time", old: binding(), new: binding(configured), want: true},
		{name: "Configured flips", old: binding(configured), new: binding(cond(configuredType, metav1.ConditionFalse, "RenderFailed", "", 2)), want: true},
		{name: "Configured reported for a new generation", old: binding(cond(configuredType, metav1.ConditionTrue, "Configured", "", 1)), new: binding(configured), want: true},
		{name: "only the message changes", old: binding(configured), new: binding(cond(configuredType, metav1.ConditionTrue, "Configured", "Rendered by provider y", 2)), want: false},
		{name: "core's own Ready write", old: binding(configured), new: binding(configured, ready), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, bindingConfiguredChanged().Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}))
		})
	}
}

// reportConfigured writes the binding's Configured condition as its executor
// does.
func reportConfigured(t *testing.T, c client.Client, entryName string, reason monitoringv1alpha1.ConfiguredReason) {
	t.Helper()
	b := getBinding(t, c, entryName)
	require.NoError(t, ssa.ApplyCondition(t.Context(), c, b, b.Status.Conditions, "provider-percona-xtradb-cluster",
		ssa.NewCondition(b, monitoringv1alpha1.MonitoringBindingConditionConfigured, reason.Status(), string(reason), ""),
	))
}

func TestDestinationReadinessChanged(t *testing.T) {
	t.Parallel()
	destination := func(attached int32, generation int64, ready ...metav1.Condition) *monitoringv1alpha1.MonitoringDestination {
		return &monitoringv1alpha1.MonitoringDestination{
			ObjectMeta: metav1.ObjectMeta{Name: "pmm-prod", Namespace: testNamespace, Generation: generation},
			Status:     monitoringv1alpha1.MonitoringDestinationStatus{AttachedInstances: attached, Conditions: ready},
		}
	}
	ready := func(status metav1.ConditionStatus, reason, message string, observedGeneration int64) metav1.Condition {
		return metav1.Condition{
			Type: monitoringv1alpha1.MonitoringDestinationConditionReady, Status: status, Reason: reason,
			Message: message, ObservedGeneration: observedGeneration,
		}
	}
	ok := ready(metav1.ConditionTrue, "Ready", "PMM 3.8.0", 2)

	tests := []struct {
		name     string
		old, new *monitoringv1alpha1.MonitoringDestination
		want     bool
	}{
		{name: "first probe", old: destination(0, 2), new: destination(0, 2, ok), want: true},
		{name: "the token is revoked", old: destination(1, 2, ok), new: destination(1, 2, ready(metav1.ConditionFalse, "Unauthorized", "401", 2)), want: true},
		{name: "a probe catches up with the generation", old: destination(1, 2, ready(metav1.ConditionTrue, "Ready", "", 1)), new: destination(1, 2, ok), want: true},
		{name: "only the message changes", old: destination(1, 2, ok), new: destination(1, 2, ready(metav1.ConditionTrue, "Ready", "PMM 3.9.0", 2)), want: false},
		{name: "only the attached count changes", old: destination(1, 2, ok), new: destination(2, 2, ok), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, destinationReadinessChanged().Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}))
		})
	}
}

func TestListBindingsForInstance(t *testing.T) {
	t.Parallel()
	in := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNamespace, UID: "uid-current"}}
	binding := func(name, namespace, instance string, owner *metav1.OwnerReference) *monitoringv1alpha1.MonitoringBinding {
		b := &monitoringv1alpha1.MonitoringBinding{ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{monitoringv1alpha1.BindingInstanceLabel: instance},
		}}
		if owner != nil {
			b.OwnerReferences = []metav1.OwnerReference{*owner}
		}
		return b
	}
	controlledBy := func(uid types.UID) *metav1.OwnerReference {
		return &metav1.OwnerReference{
			APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: testInstance, UID: uid, Controller: new(true),
		}
	}
	c := newFakeClient(t,
		binding("current", testNamespace, testInstance, controlledBy("uid-current")),
		binding("previous-incarnation", testNamespace, testInstance, controlledBy("uid-previous")),
		binding("not-controller", testNamespace, testInstance, &metav1.OwnerReference{
			APIVersion: "core.openeverest.io/v1alpha1", Kind: "Instance", Name: testInstance, UID: "uid-current",
		}),
		binding("orphan", testNamespace, testInstance, nil),
		binding("other-instance", testNamespace, "invoices", controlledBy("uid-current")),
		binding("other-namespace", "team-b", testInstance, controlledBy("uid-current")),
	)

	got, err := listBindingsForInstance(t.Context(), c, in)
	require.NoError(t, err)
	names := make([]string, 0, len(got))
	for i := range got {
		names = append(names, got[i].Name)
	}
	assert.Equal(t, []string{"current"}, names)
}
