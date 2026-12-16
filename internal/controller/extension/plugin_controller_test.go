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

package extension

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
)

func TestPluginReconcileDoesNotAddFinalizer(t *testing.T) {
	t.Parallel()
	scheme := runtime.NewScheme()
	require.NoError(t, pluginv1alpha1.AddToScheme(scheme))
	key := client.ObjectKey{Name: "plugin-hub"}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(&pluginv1alpha1.Plugin{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name},
			Spec: pluginv1alpha1.PluginSpec{
				DisplayName: "Plugin Hub",
				Enabled:     true,
				Frontend:    &pluginv1alpha1.PluginFrontend{},
			},
		}).
		WithStatusSubresource(&pluginv1alpha1.Plugin{}).
		Build()

	r := &PluginReconciler{Client: c, Scheme: scheme}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)

	got := &pluginv1alpha1.Plugin{}
	require.NoError(t, c.Get(context.Background(), key, got))
	require.Empty(t, got.Finalizers)
	require.True(t, isConditionTrue(got.Status.Conditions, ConditionTypeReady))
}
