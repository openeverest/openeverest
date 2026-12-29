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

package helmx

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/postrender"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const rendered = `---
# Source: openeverest/templates/accounts.yaml
apiVersion: v1
kind: Secret
metadata:
  name: everest-accounts
  namespace: everest-system
stringData:
  users.yaml: ""
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: everest-rbac
data:
  enabled: "false"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: everest-settings
  namespace: everest-system
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: percona-xtradb-cluster-operator
  namespace: db-a
spec:
  channel: stable-v1
  installPlanApproval: Automatic
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: percona-server-mongodb-operator
  namespace: db-a
spec:
  channel: stable-v1
`

func run(t *testing.T, pr postrender.PostRenderer) []*unstructured.Unstructured {
	t.Helper()
	out, err := pr.Run(bytes.NewBufferString(rendered))
	require.NoError(t, err)
	objs, err := DecodeManifest(out.String())
	require.NoError(t, err)
	return objs
}

func names(objs []*unstructured.Unstructured) []string {
	n := make([]string, 0, len(objs))
	for _, o := range objs {
		n = append(n, o.GetKind()+"/"+o.GetName())
	}
	return n
}

func TestDrop(t *testing.T) {
	t.Parallel()

	pr := Drop(
		Match{Kind: "Secret", Namespace: "everest-system", Name: "everest-accounts"},
		Match{Kind: "ConfigMap", Namespace: "everest-system", Name: "everest-rbac"}, // rendered without a namespace
		Match{Kind: "ConfigMap", Namespace: "other", Name: "everest-settings"},      // another namespace
	)
	objs := run(t, pr)
	want := []string{
		"ConfigMap/everest-settings",
		"Subscription/percona-xtradb-cluster-operator",
		"Subscription/percona-server-mongodb-operator",
	}
	assert.Equal(t, want, names(objs))
}

func TestReplace(t *testing.T) {
	t.Parallel()

	v1 := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name": "everest-rbac", "namespace": "everest-system",
			"uid": "u1", "resourceVersion": "42", "creationTimestamp": "2026-01-01T00:00:00Z",
			"managedFields": []any{map[string]any{"manager": "everest"}},
			"labels":        map[string]any{"app.kubernetes.io/managed-by": "Helm"},
		},
		"data": map[string]any{"enabled": "true", "policy.csv": "p, role:admin, *, *, *"},
	}}
	objs := run(t, Replace(v1))
	require.Len(t, objs, 5)
	got := objs[1]
	enabled, _, _ := unstructured.NestedString(got.Object, "data", "enabled")
	assert.Equal(t, "true", enabled)
	assert.Empty(t, got.GetUID())
	assert.Empty(t, got.GetResourceVersion())
	assert.Empty(t, got.GetManagedFields())
	assert.Equal(t, "Helm", got.GetLabels()["app.kubernetes.io/managed-by"])
	assert.Equal(t, "42", v1.GetResourceVersion(), "the input is not modified")

	missing := &unstructured.Unstructured{}
	missing.SetKind("ConfigMap")
	missing.SetName("everest-nope")
	_, err := Replace(missing).Run(bytes.NewBufferString(rendered))
	require.EqualError(t, err, "replace ConfigMap everest-nope: the chart renders no such object")
}

func TestSetSubscriptionStartingCSV(t *testing.T) {
	t.Parallel()

	objs := run(t, SetSubscriptionStartingCSV("everest-system", map[string]string{
		"db-a/percona-xtradb-cluster-operator": "percona-xtradb-cluster-operator.v1.19.0",
	}))
	pxc, psmdb := objs[3], objs[4]
	csv, _, _ := unstructured.NestedString(pxc.Object, "spec", "startingCSV")
	approval, _, _ := unstructured.NestedString(pxc.Object, "spec", "installPlanApproval")
	assert.Equal(t, "percona-xtradb-cluster-operator.v1.19.0", csv)
	assert.Equal(t, "Manual", approval)
	_, found, _ := unstructured.NestedString(psmdb.Object, "spec", "startingCSV")
	assert.False(t, found, "a Subscription without an exported CSV is left as rendered")

	// Rendered without a namespace, a Subscription is in the release's
	// namespace: one of the same name in another namespace isn't it.
	unnamespaced := func(releaseNamespace string) bool {
		out, err := SetSubscriptionStartingCSV(releaseNamespace, map[string]string{
			"db-a/percona-xtradb-cluster-operator": "percona-xtradb-cluster-operator.v1.19.0",
		}).Run(bytes.NewBufferString(strings.ReplaceAll(rendered, "  namespace: db-a\n", "")))
		require.NoError(t, err)
		return strings.Contains(out.String(), "startingCSV")
	}
	assert.True(t, unnamespaced("db-a"))
	assert.False(t, unnamespaced("db-b"))
}

func TestChain(t *testing.T) {
	t.Parallel()

	assert.Nil(t, Chain(nil, nil))
	pr := Chain(
		Drop(Match{Kind: "Secret", Name: "everest-accounts"}),
		nil,
		Drop(Match{Kind: "Subscription", Name: "percona-server-mongodb-operator"}),
	)
	objs := run(t, pr)
	want := []string{
		"ConfigMap/everest-rbac",
		"ConfigMap/everest-settings",
		"Subscription/percona-xtradb-cluster-operator",
	}
	assert.Equal(t, want, names(objs))
}
