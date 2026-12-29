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

package export

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func write(t *testing.T, c client.Client, dir string) *Export {
	t.Helper()
	ctx := t.Context()
	inv, err := inventory.Discover(ctx, c, v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)
	rels, err := helmx.DiscoverV1Releases(ctx, c, v1test.SystemNamespace, v1test.ReleaseName, inv.DBNamespaces)
	require.NoError(t, err)
	s, err := ledger.Build(ctx, c, ledger.Input{SystemNamespace: v1test.SystemNamespace, Releases: rels, Inventory: inv})
	require.NoError(t, err)
	e, err := Write(ctx, c, dir, Input{
		Cluster: report.Cluster{UID: v1test.ClusterUID, Namespace: v1test.SystemNamespace}, V1Version: v1test.Version,
		SystemNamespace: v1test.SystemNamespace, Ledger: s.Ledger, DBNamespaces: inv.DBNamespaces,
		Now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	return e
}

func TestWrite(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
	dir := filepath.Join(t.TempDir(), Dir)
	e := write(t, c, dir)

	for _, p := range []string{
		"releases/everest-system/everest/v1.json", "releases/everest-system/everest/v2.json",
		"platform/secret/everest-jwt.yaml", "platform/secret/everest-accounts.yaml",
		"platform/configmap/everest-settings.yaml", "platform/configmap/everest-rbac.yaml",
		"namespaces/everest-system.yaml", "namespaces/everest.yaml", "namespaces/everest-monitoring.yaml",
		"objects/everest/everest.percona.com/databasecluster/mig-pxc.yaml",
		"objects/everest/everest.percona.com/backupstorage/mig-s3.yaml",
		"objects/everest/pxc.percona.com/perconaxtradbcluster/mig-pxc.yaml",
		"objects/everest/operators.coreos.com/clusterserviceversion/percona-xtradb-cluster-operator.v1.20.0.yaml",
		"objects/everest-system/apps/deployment/everest-operator.yaml",
		"objects/everest-system/core/service/everest-operator-webhook-service.yaml",
		"objects/_cluster/admissionregistration.k8s.io/validatingwebhookconfiguration/everest-operator-validating-webhook-configuration.yaml",
	} {
		assert.Contains(t, e.Files, p)
	}
	assert.NotContains(t, e.Files, "platform/secret/everest-blocklist.yaml", "absent from the cluster")

	u, err := e.Object("objects/everest/everest.percona.com/databasecluster/mig-pxc.yaml")
	require.NoError(t, err)
	assert.Equal(t, "DatabaseCluster", u.GetKind())
	assert.Empty(t, u.GetManagedFields())
	jwt, err := e.Object("platform/secret/everest-jwt.yaml")
	require.NoError(t, err)
	assert.Equal(t, "Secret", jwt.GetKind())
	assert.Equal(t, "v1", jwt.GetAPIVersion())

	read, err := ReadDir(dir)
	require.NoError(t, err)
	assert.True(t, e.Equal(read))
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(state.DirMode), info.Mode().Perm(), "the export holds credentials")

	again := write(t, c, dir)
	assert.True(t, e.Equal(again), "exporting the same cluster twice gives the same export")
	_, err = os.Stat(dir + ".old")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestReadDirTampered(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
	dir := filepath.Join(t.TempDir(), Dir)
	write(t, c, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "platform", "secret", "everest-jwt.yaml"), []byte("x"), 0o600))

	_, err := ReadDir(dir)
	require.ErrorIs(t, err, ErrMismatch)
}

func TestArchive(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
	e := write(t, c, filepath.Join(t.TempDir(), Dir))

	a, err := e.Archive()
	require.NoError(t, err)
	b, err := e.Archive()
	require.NoError(t, err)
	assert.Equal(t, a, b, "archives are deterministic")

	back, err := FromArchive(a)
	require.NoError(t, err)
	assert.True(t, e.Equal(back))

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, err = zw.Write(a)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	back, err = FromArchive(gz.Bytes())
	require.NoError(t, err, "a gzipped archive reads the same")
	assert.True(t, e.Equal(back))

	_, err = FromArchive([]byte("not a tar"))
	require.Error(t, err)
}

func TestStoreAndRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
	workdir := t.TempDir()
	blobs := state.NewBlobStore(c, v1test.SystemNamespace)
	progress := state.NewStore(c, v1test.SystemNamespace)

	_, err := Read(ctx, blobs, progress, workdir)
	require.ErrorIs(t, err, os.ErrNotExist, "nothing exported yet")

	e := write(t, c, filepath.Join(workdir, Dir))
	got, err := Read(ctx, blobs, progress, workdir)
	require.NoError(t, err)
	assert.True(t, e.Equal(got), "only the work directory's")

	ref, err := Store(ctx, blobs, progress, e)
	require.NoError(t, err)
	assert.Positive(t, ref.Chunks)
	stored, err := Load(ctx, blobs, progress)
	require.NoError(t, err)
	assert.True(t, e.Equal(stored), "the copy in the cluster equals the work directory's")

	require.NoError(t, os.RemoveAll(filepath.Join(workdir, Dir)))
	got, err = Read(ctx, blobs, progress, workdir)
	require.NoError(t, err)
	assert.True(t, e.Equal(got), "only the cluster's")

	other := write(t, c, filepath.Join(workdir, Dir))
	other.Files["platform/secret/everest-jwt.yaml"] = []byte("changed")
	other.Manifest.Files = manifestFiles(other.Files)
	require.NoError(t, other.WriteDir(filepath.Join(workdir, Dir)))
	_, err = Read(ctx, blobs, progress, workdir)
	require.ErrorIs(t, err, ErrMismatch)
}
