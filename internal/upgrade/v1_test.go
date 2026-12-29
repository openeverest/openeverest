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

package upgrade

import (
	"context"
	"errors"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// v1Message is the message of the core chart's suite for its render-time
// guard, test/chart/v1-check.
const v1Message = "OpenEverest v1 runs in this cluster: the Deployment everest-operator is in the Namespace everest-system. " +
	"OpenEverest 2 can't be installed next to it, nor over it with helm upgrade: " +
	"only openeverest-v1-to-v2 moves an installation from v1 to v2. " +
	"See https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/"

func newV1Client(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.WithWatch { //nolint:ireturn
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
}

func v1Operator(namespace string) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "everest-operator", Namespace: namespace}}
}

func namespace(name string, annotations map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations}}
}

// The cases follow the suite of the core chart's render-time guard,
// test/chart/v1-check.
func TestCheckV1(t *testing.T) {
	t.Parallel()

	switched := map[string]string{contract.SwitchedAnnotation: "a0b1c2"}
	testCases := []struct {
		name    string
		objs    []client.Object
		wantErr bool
	}{
		{name: "passes when nothing is installed"},
		{
			name: "passes when everest-system holds no v1 operator",
			objs: []client.Object{namespace("everest-system", nil)},
		},
		{
			name: "passes when the v1 operator runs in another namespace",
			objs: []client.Object{namespace("everest", nil), v1Operator("everest")},
		},
		{
			name:    "refuses when the v1 operator runs in everest-system",
			objs:    []client.Object{namespace("everest-system", nil), v1Operator("everest-system")},
			wantErr: true,
		},
		{
			name: "passes while openeverest-v1-to-v2 switches the installation",
			objs: []client.Object{namespace("everest-system", switched), v1Operator("everest-system")},
		},
		{
			name: "passes with the annotation empty",
			objs: []client.Object{
				namespace("everest-system", map[string]string{contract.SwitchedAnnotation: ""}),
				v1Operator("everest-system"),
			},
		},
		{
			name: "refuses with another annotation",
			objs: []client.Object{
				namespace("everest-system", map[string]string{"migration.openeverest.io/other": "x"}),
				v1Operator("everest-system"),
			},
			wantErr: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := CheckV1(t.Context(), newV1Client(t, interceptor.Funcs{}, tc.objs...))

			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			_, ok := errors.AsType[*V1Error](err)
			require.True(t, ok, "a *V1Error, got %v", err)
			assert.Equal(t, v1Message, err.Error())
		})
	}
}

func TestCheckV1FailsClosed(t *testing.T) {
	t.Parallel()

	forbid := func(resource string) interceptor.Funcs {
		return interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if obj.GetObjectKind().GroupVersionKind().Kind == resource {
					return apierrors.NewForbidden(schema.GroupResource{Resource: resource}, key.Name, errors.New("no"))
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}
	}
	for _, kind := range []string{"Deployment", "Namespace"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c := newV1Client(t, forbid(kind), namespace("everest-system", nil), v1Operator("everest-system"))

			err := CheckV1(t.Context(), c)

			require.Error(t, err)
			assert.True(t, apierrors.IsForbidden(err), "the error wraps the API's: %v", err)
			_, isV1 := errors.AsType[*V1Error](err)
			assert.False(t, isV1, "a failed check isn't a refusal")
		})
	}
}

// TestChartV1CheckMatches keeps the core chart's render-time guard and the
// upgrade-check hook's RBAC in step with CheckV1: the chart can't import Go.
func TestChartV1CheckMatches(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../charts/openeverest/templates/_v1-check.tpl")
	require.NoError(t, err)
	define := func(name string) string {
		t.Helper()
		m := regexp.MustCompile(`\{\{- define "` + regexp.QuoteMeta(name) + `" -\}\}(.*?)\{\{- end -\}\}`).FindSubmatch(data)
		require.NotNil(t, m, "the chart defines %s", name)
		return string(m[1])
	}
	assert.Equal(t, V1OperatorDeployment, define("openeverest.v1.operatorDeployment"))
	assert.Equal(t, V1SystemNamespace, define("openeverest.v1.systemNamespace"))
	assert.Equal(t, contract.SwitchedAnnotation, define("openeverest.v1.switchedAnnotation"))
	assert.Equal(t, MigrationDocsURL, define("openeverest.v1.migrationDocs"))
	assert.Equal(t, v1MessageFormat, define("openeverest.v1.message"))

	hook, err := os.ReadFile("../../charts/openeverest/charts/openeverest-crds/templates/_helpers.tpl")
	require.NoError(t, err)
	for _, rule := range []string{
		"  - deployments\n  resourceNames:\n  - " + V1OperatorDeployment + "\n  verbs:\n  - get\n",
		"  - namespaces\n  resourceNames:\n  - " + V1SystemNamespace + "\n  verbs:\n  - get\n",
	} {
		assert.Contains(t, string(hook), rule, "the upgrade-check hook may read what CheckV1 reads")
	}
}
