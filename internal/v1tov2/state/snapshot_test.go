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

package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

func TestSnapshotWriteOnce(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().Build()
	_, err := LoadSnapshot(t.Context(), c, ns, "db-a", "orders")
	require.ErrorIs(t, err, ErrNoSnapshot)

	first := &Snapshot{
		Namespace: "db-a", Name: "orders", Engine: "pxc",
		CR:          kube.ObjRef{Kind: "PerconaXtraDBCluster", Name: "orders", UID: "cr"},
		PVCs:        map[string]types.UID{"datadir-orders-pxc-0": "pvc"},
		Credentials: map[string]map[string]string{"everest-secrets-orders": {"root": "h"}},
	}
	got, err := SaveSnapshot(t.Context(), c, ns, first)
	require.NoError(t, err)
	assert.Same(t, first, got)

	// After a crash, adopt snapshots again, after the roll: the first
	// snapshot, taken before it, stays.
	second := *first
	second.CR.UID = "other"
	got, err = SaveSnapshot(t.Context(), c, ns, &second)
	require.NoError(t, err)
	assert.Equal(t, types.UID("cr"), got.CR.UID)

	loaded, err := LoadSnapshot(t.Context(), c, ns, "db-a", "orders")
	require.NoError(t, err)
	assert.Equal(t, first.PVCs, loaded.PVCs)
	assert.Equal(t, first.Credentials, loaded.Credentials)

	require.NoError(t, DeleteSnapshots(t.Context(), c, ns))
	_, err = LoadSnapshot(t.Context(), c, ns, "db-a", "orders")
	require.ErrorIs(t, err, ErrNoSnapshot)
}
