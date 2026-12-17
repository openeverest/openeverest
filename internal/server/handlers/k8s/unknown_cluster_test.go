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

package k8s

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

// withoutCluster lists the methods of handlers.Handler that name no cluster.
// Every other method takes the cluster as its first argument after the
// context.
//
//nolint:gochecknoglobals // immutable lookup table
var withoutCluster = map[string]bool{
	"SetNext":            true,
	"ListClusters":       true,
	"GetCluster":         true,
	"GetUserPermissions": true,
	"GetSettings":        true,
	"GetWhoAmI":          true,
	// The revision is answered from the policy, never from a cluster.
	"GetAuthorizationRevision": true,
	// Reviews name clusters in their items, answered in place.
	"CreateSelfAccessReview": true,
}

// TestUnknownClusterIsNotFound calls every method of the handler that takes a
// cluster with one this server does not serve. Each must answer that the
// cluster is not found without touching the connector, which is nil here, so
// a method that reached it would panic.
func TestUnknownClusterIsNotFound(t *testing.T) {
	t.Parallel()

	h := &k8sHandler{log: zap.NewNop().Sugar()}
	handlerType := reflect.TypeFor[handlers.Handler]()
	contextType := reflect.TypeFor[context.Context]()
	errorType := reflect.TypeFor[error]()

	for method := range handlerType.Methods() {
		if withoutCluster[method.Name] {
			continue
		}
		t.Run(method.Name, func(t *testing.T) {
			t.Parallel()

			fn := method.Type
			require.GreaterOrEqual(t, fn.NumIn(), 2, "takes no cluster; list it in withoutCluster if that is right")
			require.Equal(t, contextType, fn.In(0), "takes no context first")
			require.Equal(t, reflect.String, fn.In(1).Kind(), "takes no cluster after the context; list it in withoutCluster if that is right")
			require.Equal(t, errorType, fn.Out(fn.NumOut()-1), "returns no error last")

			args := make([]reflect.Value, fn.NumIn())
			args[0] = reflect.ValueOf(context.Background())
			args[1] = reflect.ValueOf("prod")
			for j := 2; j < fn.NumIn(); j++ {
				args[j] = reflect.Zero(fn.In(j))
			}

			var out []reflect.Value
			require.NotPanics(t,
				func() { out = reflect.ValueOf(h).MethodByName(method.Name).Call(args) },
				"must resolve the cluster before it reads its arguments or the connector",
			)

			err, _ := reflect.TypeAssert[error](out[len(out)-1])
			require.Error(t, err)
			assert.True(t, handlers.IsClusterNotFound(err), "got %v", err)
			assert.True(t, k8serrors.IsNotFound(err), "got %v", err)
			assert.Equal(t, `clusters "prod" not found`, err.Error())
		})
	}
}

func TestServedCluster(t *testing.T) {
	t.Parallel()

	instance := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}}
	client := fake.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(instance, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ns1"}}).
		Build()
	h := &k8sHandler{
		log:           zap.NewNop().Sugar(),
		kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "everest-system").WithKubernetesClient(client),
	}

	t.Run("cluster", func(t *testing.T) {
		t.Parallel()

		got, err := h.GetCluster(context.Background(), ServedClusterName)
		require.NoError(t, err)
		assert.Equal(t, ServedClusterName, got.Name)

		_, err = h.GetCluster(context.Background(), "prod")
		assert.True(t, handlers.IsClusterNotFound(err), "got %v", err)
	})

	t.Run("list", func(t *testing.T) {
		t.Parallel()

		list, err := h.ListInstances(context.Background(), ServedClusterName, "ns1")
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		assert.Equal(t, "db1", list.Items[0].GetName())
	})

	t.Run("get", func(t *testing.T) {
		t.Parallel()

		got, err := h.GetInstance(context.Background(), ServedClusterName, "ns1", "db1")
		require.NoError(t, err)
		assert.Equal(t, "db1", got.GetName())
	})

	t.Run("object not found is not a cluster not found", func(t *testing.T) {
		t.Parallel()

		_, err := h.GetInstance(context.Background(), ServedClusterName, "ns1", "missing")
		require.True(t, k8serrors.IsNotFound(err), "got %v", err)
		assert.False(t, handlers.IsClusterNotFound(err))
	})
}
