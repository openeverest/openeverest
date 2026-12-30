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

package secretcache

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/common"
)

func TestHolds(t *testing.T) {
	t.Parallel()

	assert.True(t, Holds(map[string]string{common.OpenEverestDefinitionLabel: common.OpenEverestCABundleDefinition}))
	assert.True(t, Holds(map[string]string{
		common.OpenEverestDefinitionLabel: "users", common.OpenEverestMonitoringClassLabel: "pmm",
	}))
	// An empty value is still the label: the HTTP API reports such a
	// Secret as invalid, the controller still needs to see it.
	assert.True(t, Holds(map[string]string{common.OpenEverestDefinitionLabel: ""}))
	assert.False(t, Holds(nil))
	assert.False(t, Holds(map[string]string{"owner": "helm", "name": "openeverest"}))
	assert.False(t, Holds(map[string]string{common.OpenEverestMonitoringClassLabel: "pmm"}))
}

func secret(name string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a"}}
}

func newClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.WithWatch { //nolint:ireturn // the fake client
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
}

func TestReader(t *testing.T) {
	t.Parallel()

	cached := secret("pmm-token")
	cached.Labels = map[string]string{common.OpenEverestDefinitionLabel: common.OpenEverestCABundleDefinition}
	// The cache holds what its selector selects, the API server everything.
	cache := newClient(t, interceptor.Funcs{}, cached)
	api := newClient(t, interceptor.Funcs{}, cached.DeepCopy(), secret("cert-manager-ca"))
	key := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: "team-a", Name: name} }

	t.Run("a Secret the cache holds", func(t *testing.T) {
		t.Parallel()
		r := &Reader{Cache: cache, APIReader: api}
		got := &corev1.Secret{}
		require.NoError(t, r.Get(t.Context(), key("pmm-token"), got))
		assert.Equal(t, "pmm-token", got.Name)
		assert.Equal(t, ctrl.Result{}, r.Result())
	})
	t.Run("a Secret only the API server has", func(t *testing.T) {
		t.Parallel()
		r := &Reader{Cache: cache, APIReader: api}
		got := &corev1.Secret{}
		require.NoError(t, r.Get(t.Context(), key("pmm-token"), got))
		require.NoError(t, r.Get(t.Context(), key("cert-manager-ca"), got))
		assert.Equal(t, "cert-manager-ca", got.Name)
		assert.Equal(t, ctrl.Result{RequeueAfter: Resync}, r.Result(), "no event follows its changes")
	})
	t.Run("a Secret that does not exist", func(t *testing.T) {
		t.Parallel()
		r := &Reader{Cache: cache, APIReader: api}
		err := r.Get(t.Context(), key("later"), &corev1.Secret{})
		assert.True(t, apierrors.IsNotFound(err), "%v", err)
		assert.Equal(t, ctrl.Result{RequeueAfter: Resync}, r.Result(), "it may be created without the label")
	})
	t.Run("a failed read of the cache", func(t *testing.T) {
		t.Parallel()
		broken := newClient(t, interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return errors.New("unavailable")
			},
		})
		r := &Reader{Cache: broken, APIReader: api}
		err := r.Get(t.Context(), key("cert-manager-ca"), &corev1.Secret{})
		assert.ErrorContains(t, err, "unavailable")
	})
}
