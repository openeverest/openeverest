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

package kube

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// writeKubeconfig writes a kubeconfig with the contexts a and b, of the
// clusters at https://a.example and https://b.example, and current context a.
func writeKubeconfig(t *testing.T) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	for _, name := range []string{"a", "b"} {
		cfg.Clusters[name] = &clientcmdapi.Cluster{Server: "https://" + name + ".example"}
		cfg.AuthInfos[name] = &clientcmdapi.AuthInfo{Token: "token-" + name}
		cfg.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	}
	cfg.CurrentContext = "a"
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	return path
}

func TestKubeconfig(t *testing.T) {
	t.Parallel()

	kubeconfig := writeKubeconfig(t)
	testCases := []struct {
		name        string
		opts        Options
		wantContext string
		wantHost    string
	}{
		{
			name:        "the current context",
			opts:        Options{Kubeconfig: kubeconfig},
			wantContext: "a",
			wantHost:    "https://a.example",
		},
		{
			name:        "another context",
			opts:        Options{Kubeconfig: kubeconfig, Context: "b"},
			wantContext: "b",
			wantHost:    "https://b.example",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kubeContext, err := CurrentContext(tc.opts)
			require.NoError(t, err)
			assert.Equal(t, tc.wantContext, kubeContext)

			endpoint, err := EndpointOf(tc.opts)
			require.NoError(t, err)
			assert.Equal(t, Endpoint{Context: tc.wantContext, Server: tc.wantHost}, endpoint)

			cfg, err := RESTConfig(tc.opts)
			require.NoError(t, err)
			assert.Equal(t, tc.wantHost, cfg.Host)
			assert.Equal(t, "token-"+tc.wantContext, cfg.BearerToken)
			assert.InDelta(t, clientQPS, cfg.QPS, 0)
			assert.Equal(t, clientBurst, cfg.Burst)
		})
	}
}

func TestKubeconfigErrors(t *testing.T) {
	t.Parallel()

	kubeconfig := writeKubeconfig(t)

	_, err := RESTConfig(Options{Kubeconfig: kubeconfig, Context: "c"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `context "c" does not exist`)

	_, err = EndpointOf(Options{Kubeconfig: kubeconfig, Context: "c"})
	require.Error(t, err)

	missing := filepath.Join(t.TempDir(), "missing")
	_, err = CurrentContext(Options{Kubeconfig: missing})
	require.Error(t, err)
	_, err = EndpointOf(Options{Kubeconfig: missing})
	require.Error(t, err)
	_, err = NewClient(Options{Kubeconfig: missing})
	require.Error(t, err)
}

func TestClusterUID(t *testing.T) {
	t.Parallel()

	s, err := NewScheme()
	require.NoError(t, err)
	kubeSystem := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "6f0b6c1e"}}
	uid, err := ClusterUID(t.Context(), fake.NewClientBuilder().WithScheme(s).WithObjects(kubeSystem).Build())
	require.NoError(t, err)
	assert.Equal(t, "6f0b6c1e", uid)

	_, err = ClusterUID(t.Context(), fake.NewClientBuilder().WithScheme(s).Build())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read namespace kube-system, to tell which cluster this is")

	noUID := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system"}}
	_, err = ClusterUID(t.Context(), fake.NewClientBuilder().WithScheme(s).WithObjects(noUID).Build())
	require.EqualError(t, err, "namespace kube-system has no UID")
}

func TestListAndGet(t *testing.T) {
	t.Parallel()

	served := schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseCluster"}
	unserved := schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "ClusterServiceVersion"}
	// deleted is a kind whose CRD was deleted after the client discovered it.
	deleted := schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"}
	broken := schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}

	s, err := NewScheme()
	require.NoError(t, err)
	obj := func(namespace, name string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(served)
		u.SetNamespace(namespace)
		u.SetName(name)
		return u
	}
	kindOf := func(obj runtime.Object) schema.GroupVersionKind {
		gvk := obj.GetObjectKind().GroupVersionKind()
		gvk.Kind = strings.TrimSuffix(gvk.Kind, "List")
		return gvk
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithObjects(obj("a", "one"), obj("a", "two"), obj("b", "three")).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if gvk := kindOf(obj); gvk == unserved {
					return &meta.NoKindMatchError{GroupKind: gvk.GroupKind()}
				}
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				switch gvk := kindOf(list); gvk {
				case unserved:
					return &meta.NoKindMatchError{GroupKind: gvk.GroupKind()}
				case deleted:
					return apierrors.NewNotFound(schema.GroupResource{Group: gvk.Group, Resource: "perconaxtradbclusters"}, "")
				case broken:
					return apierrors.NewForbidden(schema.GroupResource{Group: gvk.Group, Resource: "perconaservermongodbs"}, "", errors.New("no"))
				}
				return c.List(ctx, list, opts...)
			},
		}).Build()

	got, err := List(t.Context(), c, served, "a")
	require.NoError(t, err)
	assert.Len(t, got, 2)

	got, err = List(t.Context(), c, served, "")
	require.NoError(t, err)
	assert.Len(t, got, 3)

	for _, gvk := range []schema.GroupVersionKind{unserved, deleted} {
		got, err = List(t.Context(), c, gvk, "a")
		require.NoError(t, err, gvk.Kind)
		assert.Empty(t, got, gvk.Kind)
	}

	_, err = List(t.Context(), c, broken, "a")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list PerconaServerMongoDB in a: ")
	_, err = List(t.Context(), c, broken, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list PerconaServerMongoDB: ")

	u, err := Get(t.Context(), c, served, "b", "three")
	require.NoError(t, err)
	assert.Equal(t, served, u.GroupVersionKind())

	_, err = Get(t.Context(), c, served, "b", "one")
	assert.True(t, apierrors.IsNotFound(err))
	_, err = Get(t.Context(), c, unserved, "b", "one")
	assert.True(t, IsNoKind(err))
}
