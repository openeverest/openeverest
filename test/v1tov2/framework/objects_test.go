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

package framework

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func state(uid string, parts map[string]string) ObjectState {
	return ObjectState{UID: types.UID(uid), Parts: parts}
}

func parts(spec, labels string) map[string]string {
	return map[string]string{PartSpec: spec, PartLabels: labels, PartAnnotations: "a", PartOwnerReferences: "o", PartFinalizers: "f"}
}

func TestDiffCluster(t *testing.T) {
	t.Parallel()
	const (
		kept     = "apps/Deployment ns/kept"
		deleted  = "apps/Deployment ns/deleted"
		replaced = "/ConfigMap ns/replaced"
		changed  = "/ConfigMap ns/changed"
		created  = "/Secret ns/created"
	)
	before := &ClusterSnapshot{Objects: map[string]ObjectState{
		kept:     state("1", parts("s", "l")),
		deleted:  state("2", parts("s", "l")),
		replaced: state("3", parts("s", "l")),
		changed:  state("4", parts("s", "l")),
	}}
	after := &ClusterSnapshot{Objects: map[string]ObjectState{
		kept:     state("1", parts("s", "l")),
		replaced: state("3b", parts("s", "l")),
		changed:  state("4", parts("s2", "l2")),
		created:  state("5", parts("s", "l")),
	}}

	t.Run("every change", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{
			"/ConfigMap ns/changed changed: labels, spec",
			"/ConfigMap ns/replaced replaced",
			"/Secret ns/created created",
			"apps/Deployment ns/deleted deleted",
		}, DiffCluster(before, after),
		)
	})

	t.Run("nothing changed", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, DiffCluster(before, before))
	})

	t.Run("a part only after", func(t *testing.T) {
		t.Parallel()
		b := &ClusterSnapshot{Objects: map[string]ObjectState{kept: state("1", map[string]string{PartSpec: "s"})}}
		a := &ClusterSnapshot{Objects: map[string]ObjectState{kept: state("1", map[string]string{PartSpec: "s", PartFinalizers: "f"})}}
		assert.Equal(t, []string{kept + " changed: finalizers"}, DiffCluster(b, a))
	})

	t.Run("allowed", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"apps/Deployment ns/deleted deleted"}, DiffCluster(before, after,
			Allow{Kind: "ConfigMap"},
			Allow{Kind: "Secret", Changes: []Change{Created}},
		),
		)
	})

	t.Run("allowed parts only", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{
			"/ConfigMap ns/changed changed: labels, spec",
			"/ConfigMap ns/replaced replaced",
		}, DiffCluster(before, after,
			Allow{Kind: "ConfigMap", Parts: []string{PartLabels}},
			Allow{Group: "apps"},
			Allow{Name: "created"},
		),
		)
	})
}

func TestAllowMatches(t *testing.T) {
	t.Parallel()
	const key = "apps/Deployment everest/pxc-operator"
	for _, tc := range []struct {
		name  string
		allow Allow
		ch    Change
		parts []string
		want  bool
	}{
		{name: "empty matches anything", ch: Deleted, want: true},
		{name: "group", allow: Allow{Group: "apps"}, ch: Changed, want: true},
		{name: "other group", allow: Allow{Group: "batch"}, ch: Changed},
		{name: "core group", allow: Allow{Group: ""}, ch: Changed, want: true},
		{name: "kind", allow: Allow{Kind: "Deployment"}, ch: Changed, want: true},
		{name: "other kind", allow: Allow{Kind: "StatefulSet"}, ch: Changed},
		{name: "namespace", allow: Allow{Namespace: "everest"}, ch: Changed, want: true},
		{name: "other namespace", allow: Allow{Namespace: "a-team"}, ch: Changed},
		{name: "name pattern", allow: Allow{Name: "pxc-*"}, ch: Changed, want: true},
		{name: "other name pattern", allow: Allow{Name: "psmdb-*"}, ch: Changed},
		{name: "change", allow: Allow{Changes: []Change{Deleted, Replaced}}, ch: Replaced, want: true},
		{name: "other change", allow: Allow{Changes: []Change{Deleted}}, ch: Created},
		{name: "parts", allow: Allow{Parts: []string{PartSpec, PartLabels}}, ch: Changed, parts: []string{PartSpec}, want: true},
		{name: "other part", allow: Allow{Parts: []string{PartLabels}}, ch: Changed, parts: []string{PartSpec, PartLabels}},
		{name: "parts allow only changed", allow: Allow{Parts: []string{PartSpec}}, ch: Deleted},
		{name: "parts and changes", allow: Allow{Parts: []string{PartSpec}, Changes: []Change{Changed, Deleted}}, ch: Deleted, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.allow.matches(key, tc.ch, tc.parts))
		})
	}
	assert.True(t, Allow{Namespace: ""}.matches("/Namespace /everest", Changed, nil), "cluster-scoped")
	assert.False(t, Allow{Namespace: "everest"}.matches("/Namespace /everest", Changed, nil), "cluster-scoped")
}

func TestObjectStateAggregatedClusterRole(t *testing.T) {
	t.Parallel()
	role := func(kind string, aggregated bool, verb string) *unstructured.Unstructured {
		o := map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": kind,
			"metadata": map[string]any{"name": "olm.og.everest-databases.admin-abc"},
			"rules":    []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{verb}}},
		}
		if aggregated {
			o["aggregationRule"] = map[string]any{"clusterRoleSelectors": []any{
				map[string]any{"matchLabels": map[string]any{"olm.opgroup.permissions/aggregate-to-admin": "everest-databases"}},
			}}
		}
		return &unstructured.Unstructured{Object: o}
	}
	spec := func(o *unstructured.Unstructured) string { return objectState(o).Parts[PartSpec] }

	assert.Equal(t, spec(role("ClusterRole", true, "get")), spec(role("ClusterRole", true, "list")),
		"the rules an aggregationRule makes are churn",
	)
	agg := role("ClusterRole", true, "get")
	other := role("ClusterRole", true, "get")
	other.Object["aggregationRule"] = map[string]any{"clusterRoleSelectors": []any{}}
	assert.NotEqual(t, spec(agg), spec(other), "the aggregationRule is the desired state")
	assert.NotEqual(t, spec(role("ClusterRole", false, "get")), spec(role("ClusterRole", false, "list")),
		"a ClusterRole's own rules are its desired state",
	)
	assert.NotEqual(t, spec(role("Role", true, "get")), spec(role("Role", true, "list")), "only ClusterRoles aggregate")
}

func TestObjectStateOperatorGroupClusterRole(t *testing.T) {
	t.Parallel()
	selector := func(api string) any {
		return map[string]any{"matchLabels": map[string]any{"olm.opgroup.permissions/aggregate-to-admin-" + api: "true"}}
	}
	role := func(owner, verb string, selectors ...any) *unstructured.Unstructured {
		o := map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole",
			"metadata": map[string]any{
				"name":   "olm.og.everest-databases.admin-abc",
				"labels": map[string]any{"olm.owner": "everest-databases", "olm.owner.namespace": "everest", "olm.owner.kind": owner},
			},
			"rules": []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{verb}}},
		}
		if len(selectors) > 0 {
			o["aggregationRule"] = map[string]any{"clusterRoleSelectors": selectors}
		}
		return &unstructured.Unstructured{Object: o}
	}
	spec := func(o *unstructured.Unstructured) string { return objectState(o).Parts[PartSpec] }

	assert.Equal(t,
		spec(role("OperatorGroup", "get", selector("pxc"), selector("psmdb"))),
		spec(role("OperatorGroup", "list", selector("psmdb"), selector("pxc"))),
		"OLM writes the selectors of an OperatorGroup's ClusterRole in any order, and the rules follow",
	)
	assert.Equal(t, spec(role("OperatorGroup", "get")), spec(role("OperatorGroup", "list")),
		"the rules of an OperatorGroup's ClusterRole churn, with no aggregationRule too",
	)
	assert.NotEqual(t,
		spec(role("OperatorGroup", "get", selector("pxc"))),
		spec(role("OperatorGroup", "get", selector("pxc"), selector("psmdb"))),
		"the selectors are the desired state",
	)
	// Each selector replaced in turn by one that sorts, in the order of
	// their hashes, before both (postgresql), between them (mongodb) and
	// after both (mysql).
	two := []any{selector("pg"), selector("valkey")}
	for i := range two {
		for _, api := range []string{"postgresql", "mongodb", "mysql"} {
			replaced := slices.Clone(two)
			replaced[i] = selector(api)
			assert.NotEqual(t,
				spec(role("OperatorGroup", "get", two...)),
				spec(role("OperatorGroup", "get", replaced...)),
				"a selector replaced, at the same count, is a change: %v", replaced,
			)
		}
	}
	assert.NotEqual(t, spec(role("ClusterServiceVersion", "get")), spec(role("ClusterServiceVersion", "list")),
		"only an OperatorGroup's ClusterRoles, by OLM's label, not by name",
	)
	assert.NotEqual(t,
		spec(role("ClusterServiceVersion", "get", selector("pxc"), selector("psmdb"))),
		spec(role("ClusterServiceVersion", "get", selector("psmdb"), selector("pxc"))),
		"the order of another ClusterRole's selectors is its own",
	)
	o := role("OperatorGroup", "get", selector("pxc"), selector("psmdb"))
	_ = spec(o)
	assert.Len(t, o.Object["rules"], 1, "the object itself isn't changed")
	selectors, _, _ := unstructured.NestedSlice(o.Object, "aggregationRule", "clusterRoleSelectors")
	assert.Equal(t, []any{selector("pxc"), selector("psmdb")}, selectors, "nor are its selectors sorted")
}

// TestSnapshotted: a ClusterSnapshot records the listable resources, but
// those that churn on their own, as the CertificateSigningRequests
// kube-controller-manager deletes an hour after their approval.
func TestSnapshotted(t *testing.T) {
	t.Parallel()
	list := []string{"get", "list", "watch"}
	for _, tc := range []struct {
		gv   schema.GroupVersion
		r    metav1.APIResource
		want bool
	}{
		{gv: schema.GroupVersion{Version: "v1"}, r: metav1.APIResource{Name: "secrets", Verbs: list}, want: true},
		{gv: schema.GroupVersion{Group: "pxc.percona.com", Version: "v1"}, r: metav1.APIResource{Name: "perconaxtradbclusters", Verbs: list}, want: true},
		{gv: schema.GroupVersion{Group: "certificates.k8s.io", Version: "v1"}, r: metav1.APIResource{Name: "certificatesigningrequests", Verbs: list}},
		{gv: schema.GroupVersion{Group: "coordination.k8s.io", Version: "v1"}, r: metav1.APIResource{Name: "leases", Verbs: list}},
		{gv: schema.GroupVersion{Version: "v1"}, r: metav1.APIResource{Name: "pods", Verbs: list}},
		{gv: schema.GroupVersion{Version: "v1"}, r: metav1.APIResource{Name: "secrets/status", Verbs: list}},
		{gv: schema.GroupVersion{Group: "authorization.k8s.io", Version: "v1"}, r: metav1.APIResource{Name: "selfsubjectaccessreviews", Verbs: []string{"create"}}},
	} {
		assert.Equal(t, tc.want, snapshotted(tc.gv, tc.r), "%s %s", tc.gv, tc.r.Name)
	}
}
