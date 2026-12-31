// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package switchover

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
)

// TestApplyPinRefusesToRecreate checks against the API server that the
// pin's apply, which carries the CR's UID, fails rather than creates the
// CR again when it was deleted, or replaced, since switch read it.
func TestApplyPinRefusesToRecreate(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	installCRDs(t, cfg, c)
	ns := kubetest.Namespace(t, c)
	ctx := t.Context()
	field := []string{"spec", "initImage"}
	const image = "percona/percona-server-mongodb-operator:1.23.1"

	cr := object(psmdbGVK(), ns, "db1", map[string]any{"spec": map[string]any{"crVersion": "1.23.1"}})
	require.NoError(t, c.Create(ctx, cr))
	ref := kube.RefOf(cr)
	require.NoError(t, applyPin(ctx, c, ref, field, image, "provider-test"))
	live := objectOf(ref)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(live), live))
	got, _, _ := unstructured.NestedString(live.Object, field...)
	assert.Equal(t, image, got, "the pin applies to the CR read")

	require.NoError(t, c.Delete(ctx, objectOf(ref)))
	gone := func() bool { return apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(live), objectOf(ref))) }
	require.Eventually(t, gone, 10*time.Second, 50*time.Millisecond)
	require.Error(t, applyPin(ctx, c, ref, field, image, "provider-test"), "the apply recreated the CR")
	err := c.Get(ctx, client.ObjectKeyFromObject(live), objectOf(ref))
	assert.True(t, apierrors.IsNotFound(err), "the CR is still gone: %v", err)

	// Replaced: another CR of the name, another UID.
	other := object(psmdbGVK(), ns, "db1", map[string]any{"spec": map[string]any{"crVersion": "1.23.1"}})
	require.NoError(t, c.Create(ctx, other))
	require.Error(t, applyPin(ctx, c, ref, field, image, "provider-test"), "the apply changed another CR")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(other), other))
	got, _, _ = unstructured.NestedString(other.Object, field...)
	assert.Empty(t, got, "the other CR isn't pinned")
}
