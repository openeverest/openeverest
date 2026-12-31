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

package ledger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestCheckCurrent(t *testing.T) {
	t.Parallel()
	ledgerOf := func(t *testing.T, c client.Client) *Survey {
		t.Helper()
		inv, err := inventory.Discover(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName)
		require.NoError(t, err)
		rels, err := helmx.DiscoverV1Releases(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName, inv.DBNamespaces)
		require.NoError(t, err)
		s, err := Build(t.Context(), c, Input{SystemNamespace: v1test.SystemNamespace, Releases: rels, Inventory: inv})
		require.NoError(t, err)
		return s
	}

	t.Run("unchanged", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
		s := ledgerOf(t, c)
		assert.Equal(t, []string{"Namespace " + v1test.DBNamespace}, refNames(s.Ledger.DBNamespaces))
		require.NoError(t, CheckCurrent(t.Context(), c, s.Ledger))
	})
	t.Run("changed", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
		s := ledgerOf(t, c)
		ctx := t.Context()

		// helm upgrade of v1, everestctl namespaces add, a database gone.
		for _, o := range v1test.ReleaseSecrets(t, v1test.NewHelmRelease(v1test.ReleaseName, 3, release.StatusDeployed, "1.18.0")) {
			require.NoError(t, c.Create(ctx, o))
		}
		require.NoError(t, c.Create(ctx, v1test.NewDBNamespace("more")))
		cr := s.Ledger.PerconaCRs[0]
		u, err := kube.Get(ctx, c, cr.GroupVersionKind(), cr.Namespace, cr.Name)
		require.NoError(t, err)
		u.SetFinalizers(nil)
		require.NoError(t, c.Update(ctx, u))
		require.NoError(t, c.Delete(ctx, u))

		err = CheckCurrent(ctx, c, s.Ledger)
		require.ErrorIs(t, err, ErrChanged)
		assert.EqualError(t, err, "the v1 installation changed since prepare: "+
			"DB namespace more was added; "+
			cr.Kind+" "+cr.Key()+" is gone; "+
			"release "+v1test.SystemNamespace+"/"+v1test.ReleaseName+" is at revision 3, prepare recorded revision 2; "+
			"run plan and prepare again",
		)
	})
	t.Run("system namespace recreated", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
		s := ledgerOf(t, c)
		s.Ledger.SystemNamespaceUID = "another"
		require.ErrorContains(t, CheckCurrent(t.Context(), c, s.Ledger), "namespace "+v1test.SystemNamespace+" was recreated")
	})
}
