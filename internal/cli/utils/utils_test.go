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

package utils

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

func TestOpenEverestNamespace(t *testing.T) {
	tests := []struct {
		name     string
		flag     string
		env      string
		wantNS   string
		wantFrom string
	}{
		{name: "the flag wins", flag: "from-flag", env: "from-env", wantNS: "from-flag", wantFrom: "--openeverest-namespace"},
		{name: "then the variable", env: "from-env", wantNS: "from-env", wantFrom: "OPENEVEREST_NAMESPACE"},
		{name: "then the default", wantNS: "openeverest-system", wantFrom: "the default"},
		{name: "blank is unset", flag: " ", env: " ", wantNS: "openeverest-system", wantFrom: "the default"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(contract.NamespaceEnv, tc.env)
			ns, from := OpenEverestNamespace(tc.flag)
			assert.Equal(t, tc.wantNS, ns)
			assert.Equal(t, tc.wantFrom, from)
		})
	}
}

func TestCheckCore(t *testing.T) {
	t.Parallel()

	controller := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openeverest-controller", Namespace: "openeverest-system"}}
	failGet := func(err error) interceptor.Funcs {
		return interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return err
		}}
	}
	failGetOf := func(name string, err error) interceptor.Funcs {
		return interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == name {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		}}
	}
	v1Operator := func(image string) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "everest-operator", Namespace: "openeverest-system"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "manager", Image: image}},
			}}},
		}
	}
	gr := schema.GroupResource{Group: "apps", Resource: "deployments"}
	tests := []struct {
		name    string
		objects []client.Object
		funcs   interceptor.Funcs
		wantErr string
		wantV1  *cli.V1Error
	}{
		{name: "installed", objects: []client.Object{controller}},
		{
			name:    "not installed",
			wantErr: "OpenEverest isn't installed in namespace openeverest-system (from the default): it has no Deployment openeverest-controller. Set --openeverest-namespace or OPENEVEREST_NAMESPACE to the namespace OpenEverest runs in; installs migrated from v1 run in everest-system",
		},
		{
			name:    "OpenEverest 1.x instead",
			objects: []client.Object{v1Operator("docker.io/perconalab/everest-operator:1.17.1")},
			wantErr: "Namespace openeverest-system runs OpenEverest 1.17.1, which openeverest doesn't manage: it manages OpenEverest 2. " +
				"Use everestctl with OpenEverest 1.x, or move the installation to OpenEverest 2 with openeverest-v1-to-v2: " +
				"https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/",
			wantV1: &cli.V1Error{Namespace: "openeverest-system", Version: "1.17.1"},
		},
		{
			name:    "OpenEverest 1.x from a registry with a port",
			objects: []client.Object{v1Operator("localhost:5000/everest-operator:v1.16.0")},
			wantV1:  &cli.V1Error{Namespace: "openeverest-system", Version: "v1.16.0"},
		},
		{
			name:    "OpenEverest 1.x of an unknown version",
			objects: []client.Object{v1Operator("everest-operator:latest")},
			wantV1:  &cli.V1Error{Namespace: "openeverest-system"},
		},
		{
			name:    "not allowed to look for 1.x",
			funcs:   failGetOf("everest-operator", k8serrors.NewForbidden(gr, "everest-operator", errors.New("no"))),
			wantErr: "OpenEverest isn't installed in namespace openeverest-system (from the default)",
		},
		{name: "not allowed to look", funcs: failGet(k8serrors.NewForbidden(gr, "openeverest-controller", errors.New("no"))), wantErr: ""},
		{name: "cannot look", funcs: failGet(errors.New("connection refused")), wantErr: "check that OpenEverest runs in namespace openeverest-system: connection refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithObjects(tc.objects...).WithInterceptorFuncs(tc.funcs).Build()
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "openeverest-system").WithKubernetesClient(c)

			err := checkCore(t.Context(), zap.NewNop().Sugar(), k, "the default")
			if tc.wantV1 != nil {
				v1, ok := errors.AsType[*cli.V1Error](err)
				require.True(t, ok, "a *cli.V1Error, got %v", err)
				assert.Equal(t, tc.wantV1, v1)
				if tc.wantErr != "" {
					require.EqualError(t, err, tc.wantErr)
				}
				return
			}
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			if tc.name == "not installed" {
				require.EqualError(t, err, tc.wantErr)
				var notFound *CoreNotFoundError
				require.ErrorAs(t, err, &notFound)
				assert.Equal(t, &CoreNotFoundError{Namespace: "openeverest-system", From: "the default"}, notFound)
			}
		})
	}
}
