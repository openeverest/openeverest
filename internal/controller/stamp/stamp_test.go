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

package stamp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
)

const (
	namespace  = "openeverest-system"
	other      = "other-system"
	otherCRD   = "providers.core.openeverest.io"
	missingCRD = "backups.backup.openeverest.io"
)

func now() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) }

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	return scheme
}

func crd(name string, annotations map[string]string) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations},
	}
}

func stamped(ns string) map[string]string {
	return map[string]string{contract.SystemNamespaceAnnotation: ns}
}

// lease returns the leader-election Lease of the other core, renewed ago.
func lease(holder string, ago time.Duration) *coordinationv1.Lease {
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: other, Name: LeaderElectionID},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       new(holder),
			LeaseDurationSeconds: ptr.To[int32](15),
			RenewTime:            &metav1.MicroTime{Time: now().Add(-ago)},
		},
	}
}

func stamper(c client.Client) *Stamper {
	return &Stamper{
		Client:    c,
		Namespace: namespace,
		CRDs:      []string{missingCRD, InterlockCRD, otherCRD},
		Now:       now,
		Log:       logr.Discard(),
	}
}

func annotationsOf(t *testing.T, c client.Client, name string) map[string]string {
	t.Helper()
	got := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: name}, got))
	return got.Annotations
}

// countPatches counts the patches the client sends.
func countPatches(n *int) interceptor.Funcs {
	return interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			*n++
			return c.Patch(ctx, obj, patch, opts...)
		},
	}
}

func TestRun(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		objects []client.Object
		// wantFrom is the namespace the CRDs name afterwards.
		wantFrom string
		// wantOther is the namespace of the core Run refuses to start beside.
		wantOther string
	}{
		{
			name:     "no stamp",
			objects:  []client.Object{crd(InterlockCRD, nil), crd(otherCRD, nil)},
			wantFrom: namespace,
		},
		{
			name:     "a stamp of its own",
			objects:  []client.Object{crd(InterlockCRD, stamped(namespace)), crd(otherCRD, nil)},
			wantFrom: namespace,
		},
		{
			name: "a live stamp of another core",
			objects: []client.Object{
				crd(InterlockCRD, stamped(other)), crd(otherCRD, stamped(other)),
				lease("other-controller-abc", 5*time.Second),
			},
			wantFrom:  other,
			wantOther: other,
		},
		{
			name: "a stamp whose Lease expired",
			objects: []client.Object{
				crd(InterlockCRD, stamped(other)), crd(otherCRD, stamped(other)),
				lease("other-controller-abc", time.Minute),
			},
			wantFrom: namespace,
		},
		{
			name: "a stamp whose leader stepped down",
			objects: []client.Object{
				crd(InterlockCRD, stamped(other)), crd(otherCRD, nil),
				lease("", time.Second),
			},
			wantFrom: namespace,
		},
		{
			name:     "a stamp whose namespace is gone",
			objects:  []client.Object{crd(InterlockCRD, stamped(other)), crd(otherCRD, nil)},
			wantFrom: namespace,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(tc.objects...).Build()

			err := stamper(c).Run(context.Background())

			if tc.wantOther != "" {
				var another *AnotherCoreError
				require.ErrorAs(t, err, &another)
				assert.Equal(t, tc.wantOther, another.Namespace)
				assert.Contains(t, err.Error(), "OpenEverest already runs in namespace "+tc.wantOther)
			} else {
				require.NoError(t, err)
			}
			for _, name := range []string{InterlockCRD, otherCRD} {
				got := annotationsOf(t, c, name)
				assert.Equal(t, tc.wantFrom, got[contract.SystemNamespaceAnnotation], name)
			}
		})
	}
}

func TestRunKeepsOtherAnnotations(t *testing.T) {
	t.Parallel()
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).
		WithObjects(crd(InterlockCRD, map[string]string{contract.VersionAnnotation: "2.0.0"}), crd(otherCRD, nil)).Build()

	require.NoError(t, stamper(c).Run(context.Background()))

	assert.Equal(t, map[string]string{
		contract.VersionAnnotation:         "2.0.0",
		contract.SystemNamespaceAnnotation: namespace,
	}, annotationsOf(t, c, InterlockCRD))
}

func TestRunWritesNothingWhenStamped(t *testing.T) {
	t.Parallel()
	var patches int
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).
		WithObjects(crd(InterlockCRD, stamped(namespace)), crd(otherCRD, stamped(namespace))).
		WithInterceptorFuncs(countPatches(&patches)).Build()

	require.NoError(t, stamper(c).Run(context.Background()))

	assert.Zero(t, patches)
}

// Another core claims the CRD between the read and the write: the write
// fails on the resourceVersion, and the second read finds the other core.
func TestRunOnAWriteConflict(t *testing.T) {
	t.Parallel()
	var patches int
	raced := false
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).
		WithObjects(crd(InterlockCRD, nil), crd(otherCRD, nil), lease("other-controller-abc", time.Second)).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				patches++
				if !raced && obj.GetName() == InterlockCRD {
					raced = true
					theirs := &apiextensionsv1.CustomResourceDefinition{}
					require.NoError(t, c.Get(ctx, client.ObjectKey{Name: InterlockCRD}, theirs))
					theirs.Annotations = stamped(other)
					require.NoError(t, c.Update(ctx, theirs))
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).Build()

	err := stamper(c).Run(context.Background())

	var another *AnotherCoreError
	require.ErrorAs(t, err, &another)
	assert.Equal(t, other, another.Namespace)
	assert.Equal(t, "other-controller-abc", another.Holder)
	assert.Equal(t, 1, patches, "the conflicting write is the only one")
	assert.Equal(t, other, annotationsOf(t, c, InterlockCRD)[contract.SystemNamespaceAnnotation])
}

func TestRunGivesUpAfterRepeatedConflicts(t *testing.T) {
	t.Parallel()
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(crd(InterlockCRD, nil)).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				return apierrors.NewConflict(apiextensionsv1.Resource("customresourcedefinitions"), InterlockCRD, nil)
			},
		}).Build()

	err := stamper(c).Run(context.Background())

	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err))
}

func TestRunNeedsTheInterlockCRD(t *testing.T) {
	t.Parallel()
	c := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(crd(otherCRD, nil)).Build()

	err := stamper(c).Run(context.Background())

	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err))
	assert.NotContains(t, annotationsOf(t, c, otherCRD), contract.SystemNamespaceAnnotation)
}

func TestCoreCRDs(t *testing.T) {
	t.Parallel()

	names, err := CoreCRDs()

	require.NoError(t, err)
	assert.Contains(t, names, InterlockCRD)
	assert.IsIncreasing(t, names)
	for _, name := range names {
		assert.Regexp(t, `^[a-z]+\.[a-z]+\.openeverest\.io$`, name)
	}
}

// The kustomize deployment grants the controller the stamp on exactly the
// core CRDs, as the chart does, and needs updating with them.
func TestKustomizeRoleNamesTheCoreCRDs(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "config", "rbac", "crd_stamp_role.yaml"))
	require.NoError(t, err)
	var role rbacv1.ClusterRole
	require.NoError(t, yaml.Unmarshal(data, &role))
	names, err := CoreCRDs()
	require.NoError(t, err)

	assert.Equal(t, []rbacv1.PolicyRule{
		{
			APIGroups:     []string{"apiextensions.k8s.io"},
			Resources:     []string{"customresourcedefinitions"},
			ResourceNames: names,
			Verbs:         []string{"get", "patch"},
		},
		{
			APIGroups:     []string{"coordination.k8s.io"},
			Resources:     []string{"leases"},
			ResourceNames: []string{LeaderElectionID},
			Verbs:         []string{"get"},
		},
	}, role.Rules)
}
