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

package rollback

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
)

// TestFreezeCRD: on an API server with every CRD of v2, the Provider CRD
// takes the freeze; it then rejects every create and update of a
// Provider, but deletes. The step finds the CRD holding a Provider and
// unfreezes it, so the Provider can be changed and deleted again. Once it
// is gone, the step freezes every CRD, proves each freeze with dry-run
// creates of an object its schema accepts, and deletes them all.
func TestFreezeCRD(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ctx := t.Context()

	started := time.Now()
	files, err := filepath.Glob("../../../config/crd/bases/*.openeverest.io_*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	crds := make([]*unstructured.Unstructured, 0, len(files))
	var crd *unstructured.Unstructured
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // a file of the repository.
		require.NoError(t, err)
		u := &unstructured.Unstructured{}
		require.NoError(t, yaml.Unmarshal(data, &u.Object))
		require.NoError(t, c.Create(ctx, u))
		t.Cleanup(func() { _ = c.Delete(context.WithoutCancel(ctx), u) })
		crds = append(crds, u)
		if u.GetName() == "providers.core.openeverest.io" {
			crd = u
		}
	}
	require.NotNil(t, crd)
	provider := func(name string) *unstructured.Unstructured {
		u := obj("core.openeverest.io/v1alpha1", "Provider", "", name, "")
		u.Object["spec"] = make(map[string]any)
		return u
	}
	kept := provider("kept")
	created := func() bool { return c.Create(ctx, kept.DeepCopy()) == nil }
	require.Eventually(t, created, 30*time.Second, 100*time.Millisecond, "a Provider is valid")

	f := newFixture(t, nil)
	f.sc.Client = c
	require.NoError(t, freezeCRD(ctx, f.sc, crd))
	require.NoError(t, freezeCRD(ctx, f.sc, crd), "once frozen, it is left as it is")
	assert.Contains(t, f.out.String(), "freeze the CRD providers.core.openeverest.io")

	frozenNow := func() bool {
		late := provider("late")
		err := c.Create(ctx, late)
		if err == nil {
			// Before the API server enforced the freeze.
			require.NoError(t, c.Delete(ctx, late))
		}
		return apierrors.IsInvalid(err) && assert.ErrorContains(t, err, "rolling back to v1")
	}
	require.Eventually(t, frozenNow, 30*time.Second, 100*time.Millisecond, "no Provider can be created")
	got := provider("kept")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(got), got))
	got.SetLabels(map[string]string{"changed": "yes"})
	assert.True(t, apierrors.IsInvalid(c.Update(ctx, got.DeepCopy())), "nor changed")

	o := (&fakeHelm{}).options(Options{SwitchStarted: started, SystemNamespace: kubetest.Namespace(t, c)})
	run := stepByID(t, o, StepDeleteV2Leftovers)
	require.ErrorContains(t, run(ctx, f), "providers.core.openeverest.io (1)")
	assert.Contains(t, f.out.String(), "unfreeze the CRD providers.core.openeverest.io")
	changed := func() bool {
		u := provider("kept")
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(u), u))
		u.SetLabels(map[string]string{"changed": "yes"})
		return c.Update(ctx, u) == nil
	}
	require.Eventually(t, changed, 30*time.Second, 100*time.Millisecond, "unfrozen, the Provider can be changed again")

	require.NoError(t, c.Delete(ctx, got), "deletes pass")
	require.NoError(t, run(ctx, f))
	for _, u := range crds {
		assert.Contains(t, f.out.String(), "delete the CRD "+u.GetName()+":", "its freeze is proven, and it is deleted")
	}
	deleted := func() bool {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(crdGVK)
		return apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(crd), u))
	}
	require.Eventually(t, deleted, 30*time.Second, 100*time.Millisecond, "the CRD is deleted")
}
