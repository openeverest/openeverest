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

package ssa_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/kube-openapi/pkg/validation/spec"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	common "github.com/openeverest/openeverest/api/v2/common/v1"
	contractmonitoring "github.com/openeverest/openeverest/api/v2/contract/monitoring"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/v2/internal/controller/ssa"
)

func newBinding() *monitoringv1.MonitoringBinding {
	return &monitoringv1.MonitoringBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "orders-pmm-1a2b3c4d", Namespace: "team-a", Generation: 2},
		Spec: monitoringv1.MonitoringBindingSpec{
			InstanceRef:    common.ObjectRef{Name: "orders"},
			DestinationRef: common.MonitoringDestinationRef{Kind: "MonitoringDestination", Name: "pmm-prod"},
		},
	}
}

// newFakeClient returns a fake client whose server-side apply follows the
// MonitoringBinding CRD schema (listType=map conditions) instead of treating
// every list as atomic.
func newFakeClient(t *testing.T, objs ...client.Object) client.Client { //nolint:ireturn // the fake is used through the client interface
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, monitoringv1.AddToScheme(scheme))

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "crds", "monitoring.openeverest.io_monitoringbindings.yaml"))
	require.NoError(t, err)
	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, yaml.Unmarshal(raw, crd))
	models := make(map[string]*spec.Schema)
	for _, v := range crd.Spec.Versions {
		js, err := json.Marshal(v.Schema.OpenAPIV3Schema)
		require.NoError(t, err)
		s := &spec.Schema{}
		require.NoError(t, json.Unmarshal(js, s))
		s.AddExtension("x-kubernetes-group-version-kind", []any{
			map[string]any{"group": crd.Spec.Group, "version": v.Name, "kind": crd.Spec.Names.Kind},
		})
		models[crd.Spec.Group+"."+v.Name+"."+crd.Spec.Names.Kind] = s
	}
	tc, err := managedfields.NewTypeConverter(models, false)
	require.NoError(t, err)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithTypeConverters(tc, managedfields.NewDeducedTypeConverter()).
		WithObjects(objs...).
		WithStatusSubresource(&monitoringv1.MonitoringBinding{}).
		Build()
}

func TestApplyConditionKeepsOtherWritersConditions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := newFakeClient(t, newBinding())

	b := &monitoringv1.MonitoringBinding{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(newBinding()), b))
	accepted := ssa.NewCondition(b, monitoringv1.MonitoringBindingConditionAccepted, metav1.ConditionTrue, monitoringv1.ReasonAccepted, "")
	require.NoError(t, ssa.ApplyCondition(ctx, c, b, b.Status.Conditions, contractmonitoring.MaterializerFieldOwner, accepted))

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
	configured := ssa.NewCondition(b, monitoringv1.MonitoringBindingConditionConfigured, metav1.ConditionFalse, string(monitoringv1.ReasonRenderFailed), "bad url")
	require.NoError(t, ssa.ApplyCondition(ctx, c, b, b.Status.Conditions, "openeverest.io/monitoring-test", configured))

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
	gotAccepted := meta.FindStatusCondition(b.Status.Conditions, monitoringv1.MonitoringBindingConditionAccepted)
	require.NotNil(t, gotAccepted)
	assert.Equal(t, metav1.ConditionTrue, gotAccepted.Status)
	assert.Equal(t, int64(2), gotAccepted.ObservedGeneration)
	gotConfigured := meta.FindStatusCondition(b.Status.Conditions, monitoringv1.MonitoringBindingConditionConfigured)
	require.NotNil(t, gotConfigured)
	assert.Equal(t, metav1.ConditionFalse, gotConfigured.Status)
	assert.Equal(t, "RenderFailed", gotConfigured.Reason)
	assert.Equal(t, "bad url", gotConfigured.Message)
}

func TestApplyConditionLastTransitionTime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := newFakeClient(t, newBinding())
	since := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))

	b := &monitoringv1.MonitoringBinding{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(newBinding()), b))
	first := ssa.NewCondition(b, monitoringv1.MonitoringBindingConditionAccepted, metav1.ConditionFalse, monitoringv1.ReasonDestinationNotFound, "")
	first.LastTransitionTime = since
	require.NoError(t, ssa.ApplyCondition(ctx, c, b, b.Status.Conditions, contractmonitoring.MaterializerFieldOwner, first))

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
	sameStatus := ssa.NewCondition(b, monitoringv1.MonitoringBindingConditionAccepted, metav1.ConditionFalse, monitoringv1.ReasonClassNotFound, "")
	require.NoError(t, ssa.ApplyCondition(ctx, c, b, b.Status.Conditions, contractmonitoring.MaterializerFieldOwner, sameStatus))

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
	got := meta.FindStatusCondition(b.Status.Conditions, monitoringv1.MonitoringBindingConditionAccepted)
	require.NotNil(t, got)
	assert.Equal(t, "ClassNotFound", got.Reason)
	assert.True(t, since.Equal(&got.LastTransitionTime), "unchanged status keeps lastTransitionTime, got %s", got.LastTransitionTime)

	flipped := ssa.NewCondition(b, monitoringv1.MonitoringBindingConditionAccepted, metav1.ConditionTrue, monitoringv1.ReasonAccepted, "")
	require.NoError(t, ssa.ApplyCondition(ctx, c, b, b.Status.Conditions, contractmonitoring.MaterializerFieldOwner, flipped))

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(b), b))
	got = meta.FindStatusCondition(b.Status.Conditions, monitoringv1.MonitoringBindingConditionAccepted)
	require.NotNil(t, got)
	assert.Equal(t, metav1.ConditionTrue, got.Status)
	assert.True(t, got.LastTransitionTime.After(since.Time), "a status change moves lastTransitionTime, got %s", got.LastTransitionTime)
}

func TestConditionsCurrent(t *testing.T) {
	t.Parallel()
	since := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	existing := []metav1.Condition{
		{Type: "Accepted", Status: metav1.ConditionTrue, Reason: "Accepted", Message: "ok", ObservedGeneration: 2, LastTransitionTime: since},
		{Type: "Ready", Status: metav1.ConditionFalse, Reason: "Probing", ObservedGeneration: 2, LastTransitionTime: since},
	}
	same := existing[0]
	same.LastTransitionTime = metav1.Now()
	changed := func(mutate func(*metav1.Condition)) metav1.Condition {
		c := same
		mutate(&c)
		return c
	}

	for _, tc := range []struct {
		name  string
		conds []metav1.Condition
		want  bool
	}{
		{name: "unchanged but for lastTransitionTime", conds: []metav1.Condition{same}, want: true},
		{name: "none", want: true},
		{name: "status", conds: []metav1.Condition{changed(func(c *metav1.Condition) { c.Status = metav1.ConditionFalse })}},
		{name: "reason", conds: []metav1.Condition{changed(func(c *metav1.Condition) { c.Reason = "Other" })}},
		{name: "message", conds: []metav1.Condition{changed(func(c *metav1.Condition) { c.Message = "other" })}},
		{name: "observedGeneration", conds: []metav1.Condition{changed(func(c *metav1.Condition) { c.ObservedGeneration = 3 })}},
		{name: "a condition not there yet", conds: []metav1.Condition{same, changed(func(c *metav1.Condition) { c.Type = "Deleting" })}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ssa.ConditionsCurrent(existing, tc.conds))
		})
	}
}
