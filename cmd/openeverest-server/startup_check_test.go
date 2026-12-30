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

package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

func TestStartupCheck(t *testing.T) {
	t.Parallel()

	crdsAt := func(t *testing.T, version string) []client.Object {
		t.Helper()
		names, err := upgrade.CoreCRDs()
		require.NoError(t, err)
		objs := make([]client.Object, 0, len(names))
		for _, name := range names {
			objs = append(objs, &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
				Name: name, Annotations: map[string]string{contract.VersionAnnotation: version},
			}})
		}
		return objs
	}
	forbidden := interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewForbidden(apiextensionsv1.Resource("customresourcedefinitions"), key.Name, errors.New("no"))
		},
	}
	testCases := []struct {
		name      string
		objs      func(t *testing.T) []client.Object
		funcs     interceptor.Funcs
		wantV1    bool
		wantCRDs  bool
		wantError bool
	}{
		{name: "starts on its CRDs", objs: func(t *testing.T) []client.Object { t.Helper(); return crdsAt(t, contract.Version) }},
		{name: "starts on newer CRDs", objs: func(t *testing.T) []client.Object { t.Helper(); return crdsAt(t, "999.0.0") }},
		{
			name:     "refuses older CRDs",
			objs:     func(t *testing.T) []client.Object { t.Helper(); return crdsAt(t, "2.0.0-alpha.1") },
			wantCRDs: true,
		},
		{name: "refuses a cluster without its CRDs", objs: func(*testing.T) []client.Object { return nil }, wantCRDs: true},
		{
			name: "refuses next to v1",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return append(crdsAt(t, contract.Version),
					&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "everest-system"}},
					&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "everest-operator", Namespace: "everest-system"}})
			},
			wantV1: true,
		},
		{
			name: "refuses when it may not read the CRDs", objs: func(*testing.T) []client.Object { return nil },
			funcs: forbidden, wantError: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			require.NoError(t, apiextensionsv1.AddToScheme(scheme))
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objs(t)...).WithInterceptorFuncs(tc.funcs).Build()

			err := startupCheck(t.Context(), c, "openeverest-system")

			switch {
			case tc.wantV1:
				_, ok := errors.AsType[*upgrade.V1Error](err)
				assert.True(t, ok, "a *upgrade.V1Error, got %v", err)
			case tc.wantCRDs:
				_, ok := errors.AsType[*upgrade.CRDsError](err)
				assert.True(t, ok, "a *upgrade.CRDsError, got %v", err)
			case tc.wantError:
				require.Error(t, err)
				assert.True(t, apierrors.IsForbidden(err), "a forbidden read fails the check: %v", err)
			default:
				require.NoError(t, err)
			}
		})
	}
}
