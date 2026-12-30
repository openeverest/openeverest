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
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/api/v2/crds"
)

func newCRDClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.WithWatch { //nolint:ireturn
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
}

// coreCRDsAt returns every core CRD carrying version, except those named
// in skip; version "" leaves the annotation out.
func coreCRDsAt(t *testing.T, version string, skip ...string) []client.Object {
	t.Helper()
	names, err := CoreCRDs()
	require.NoError(t, err)
	var objs []client.Object
	for _, name := range names {
		if slices.Contains(skip, name) {
			continue
		}
		crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if version != "" {
			crd.Annotations = map[string]string{contract.VersionAnnotation: version}
		}
		objs = append(objs, crd)
	}
	return objs
}

func TestCoreCRDs(t *testing.T) {
	t.Parallel()

	names, err := CoreCRDs()

	require.NoError(t, err)
	assert.Contains(t, names, "instances.core.openeverest.io")
	assert.Contains(t, names, "backups.backup.openeverest.io")
	assert.True(t, slices.IsSorted(names))
}

// The chart's openeverest-crd-reader ClusterRole, which lets core get the
// CRDs it checks, names the CRDs of charts/openeverest/crds/.
func TestCoreCRDsAreTheChartCRDs(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("..", "..", "charts", "openeverest", "crds", "*.yaml"))
	require.NoError(t, err)
	chart := make([]string, 0, len(files))
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // a file of this repository
		require.NoError(t, err)
		var crd metav1.PartialObjectMetadata
		require.NoError(t, yaml.Unmarshal(data, &crd), f)
		chart = append(chart, crd.Name)
	}
	slices.Sort(chart)

	names, err := CoreCRDs()

	require.NoError(t, err)
	assert.Equal(t, chart, names)
}

func TestCheckCRDs(t *testing.T) {
	t.Parallel()

	const required = "2.1.0"
	testCases := []struct {
		name        string
		crds        func(t *testing.T) []client.Object
		required    string
		wantMissing []string
		wantOlder   map[string]string
	}{
		{name: "passes on CRDs of its contract version", crds: func(t *testing.T) []client.Object {
			t.Helper()
			return coreCRDsAt(t, required)
		}},
		{name: "passes on newer CRDs, which go first in an upgrade", crds: func(t *testing.T) []client.Object {
			t.Helper()
			return coreCRDsAt(t, "2.2.0")
		}},
		{
			name: "passes a development build on the CRDs of its tree", required: "2.1.0-alpha.1.next",
			crds: func(t *testing.T) []client.Object {
				t.Helper()
				return coreCRDsAt(t, "2.1.0-alpha.1.next")
			},
		},
		{
			name: "refuses a development build on the CRDs of the release before", required: "2.1.0-alpha.1.next",
			crds: func(t *testing.T) []client.Object {
				t.Helper()
				return coreCRDsAt(t, "2.1.0-alpha.1")
			},
			wantOlder: map[string]string{"instances.core.openeverest.io": "2.1.0-alpha.1"},
		},
		{
			name: "refuses an older CRD",
			crds: func(t *testing.T) []client.Object {
				t.Helper()
				older := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
					Name: "instances.core.openeverest.io", Annotations: map[string]string{contract.VersionAnnotation: "2.0.0"},
				}}
				return append(coreCRDsAt(t, required, older.Name), older)
			},
			wantOlder: map[string]string{"instances.core.openeverest.io": "2.0.0"},
		},
		{
			name: "refuses a CRD without a contract version",
			crds: func(t *testing.T) []client.Object {
				t.Helper()
				return coreCRDsAt(t, "")
			},
			wantOlder: map[string]string{"instances.core.openeverest.io": ""},
		},
		{
			name: "refuses a missing CRD",
			crds: func(t *testing.T) []client.Object {
				t.Helper()
				return coreCRDsAt(t, required, "backups.backup.openeverest.io")
			},
			wantMissing: []string{"backups.backup.openeverest.io"},
		},
		{
			name:        "refuses a cluster without CRDs",
			crds:        func(*testing.T) []client.Object { return nil },
			wantMissing: []string{"instances.core.openeverest.io"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := tc.required
			if want == "" {
				want = required
			}
			c := newCRDClient(t, interceptor.Funcs{}, tc.crds(t)...)

			err := checkCRDs(t.Context(), c, "openeverest-system", want)

			if tc.wantMissing == nil && tc.wantOlder == nil {
				require.NoError(t, err)
				return
			}
			crdsErr, ok := errors.AsType[*CRDsError](err)
			require.True(t, ok, "a *CRDsError, got %v", err)
			for _, name := range tc.wantMissing {
				assert.Contains(t, crdsErr.Missing, name)
			}
			for name, v := range tc.wantOlder {
				assert.Contains(t, crdsErr.Older, name)
				assert.Equal(t, v, crdsErr.Older[name])
			}
			assert.Contains(t, err.Error(), "Upgrade the CRDs first: helm upgrade --install openeverest-crds "+
				"oci://ghcr.io/openeverest/charts/openeverest-crds")
			assert.Contains(t, err.Error(), "--namespace openeverest-system --take-ownership.")
		})
	}
}

func TestCRDsErrorMessage(t *testing.T) {
	t.Parallel()

	problems := "(missing: backups.backup.openeverest.io; instances.core.openeverest.io carries 2.0.0; " +
		"plugins.extensions.openeverest.io carries no contract version). "
	testCases := []struct {
		name, namespace, release, want string
	}{
		{
			name: "a release's build", namespace: "openeverest-system", release: "2.1.0",
			want: "OpenEverest needs its CRDs at contract version 2.1.0 or newer " + problems +
				"Upgrade the CRDs first: helm upgrade --install openeverest-crds " +
				"oci://ghcr.io/openeverest/charts/openeverest-crds --version 2.1.0 " +
				"--namespace openeverest-system --take-ownership. " +
				"See https://openeverest.io/docs/current/upgrade/upgrade_with_helm/",
		},
		{
			name: "a development build out of a cluster",
			want: "OpenEverest needs its CRDs at contract version 2.1.0 or newer " + problems +
				"Upgrade the CRDs first: helm upgrade --install openeverest-crds " +
				"oci://ghcr.io/openeverest/charts/openeverest-crds --namespace <namespace> --take-ownership. " +
				"See https://openeverest.io/docs/current/upgrade/upgrade_with_helm/",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := &CRDsError{
				Required:  "2.1.0",
				Missing:   []string{"backups.backup.openeverest.io"},
				Older:     map[string]string{"plugins.extensions.openeverest.io": "", "instances.core.openeverest.io": "2.0.0"},
				Namespace: tc.namespace,
				Release:   tc.release,
			}

			assert.Equal(t, tc.want, err.Error())
		})
	}
}

func TestReleaseVersion(t *testing.T) {
	t.Parallel()

	for build, want := range map[string]string{
		"v2.0.1":              "2.0.1",
		"2.0.1":               "2.0.1",
		"v2.1.0-rc.1":         "2.1.0-rc.1",
		"v2.0.0-alpha.2":      "2.0.0-alpha.2",
		"v0.0.0-a1b2c3d":      "",
		"v2.0.0-dev.4":        "",
		"v2.0.0-alpha.2.next": "",
		"":                    "",
		"main":                "",
	} {
		assert.Equal(t, want, releaseVersion(build), build)
	}
}

func TestCheckCRDsFailsClosed(t *testing.T) {
	t.Parallel()
	c := newCRDClient(t, interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewForbidden(apiextensionsv1.Resource("customresourcedefinitions"), key.Name, errors.New("no"))
		},
	}, coreCRDsAt(t, contract.Version)...)

	err := CheckCRDs(t.Context(), c, "openeverest-system")

	require.Error(t, err)
	assert.True(t, apierrors.IsForbidden(err))
	_, refused := errors.AsType[*CRDsError](err)
	assert.False(t, refused, "a failed read isn't a refusal")
}

// This checkout's core runs on this checkout's CRDs, as make deploy and
// Tilt apply them.
func TestCheckCRDsPassesOnThisCheckoutsCRDs(t *testing.T) {
	t.Parallel()
	files, err := fs.Glob(crds.CRDs, "*.yaml")
	require.NoError(t, err)
	objs := make([]client.Object, 0, len(files))
	for _, f := range files {
		data, err := crds.CRDs.ReadFile(f)
		require.NoError(t, err)
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, yaml.Unmarshal(data, crd), f)
		objs = append(objs, crd)
	}
	c := newCRDClient(t, interceptor.Funcs{}, objs...)

	require.NoError(t, CheckCRDs(t.Context(), c, "openeverest-system"))
}
