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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// exportFiles returns an export with the DB namespace release's record,
// the accounts Secret and a namespace, as prepare writes it.
func exportFiles(t *testing.T) Files {
	t.Helper()
	s, rel := dbNamespaceRecord(t)
	recJSON, err := json.Marshal(s)
	require.NoError(t, err)
	rel.Version = 0
	relJSON, err := json.Marshal(rel)
	require.NoError(t, err)
	return Files{
		"releases/everest/everest/v1.json":                            recJSON,
		"releases/everest/everest/v9.json":                            relJSON,
		"platform/secret/everest-accounts.yaml":                       []byte("metadata:\n  name: everest-accounts\n  namespace: everest-system\ndata:\n  users.yaml: djE=\n"),
		"platform/configmap/everest-rbac.yaml":                        []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-rbac\n  namespace: everest-system\n"),
		"namespaces/everest.yaml":                                     []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: everest\n  labels:\n    app.kubernetes.io/managed-by: everest\n"),
		"objects/everest/pxc.percona.com/PerconaXtraDBCluster/a.yaml": []byte("kind: PerconaXtraDBCluster\n"),
		"objects/everest-system/core/service/everest.yaml":            []byte("metadata:\n  name: everest\n  namespace: everest-system\n"),
		"objects/everest-system/apps/deployment/everest-server.yaml":  []byte("kind: Deployment\n"),
	}
}

// newExport returns files as an export, with its manifest.
func newExport(files Files) *export.Export {
	e := &export.Export{Files: files, Manifest: export.Manifest{SchemaVersion: export.SchemaVersion, V1Version: "1.17.1"}}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		sum := sha256.Sum256(files[p])
		e.Manifest.Files = append(e.Manifest.Files, export.File{Path: p, SHA256: hex.EncodeToString(sum[:]), Size: len(files[p])})
	}
	return e
}

func TestParseExport(t *testing.T) {
	t.Parallel()

	e, err := ParseExport(exportFiles(t))
	require.NoError(t, err)
	require.Len(t, e.Releases, 2)
	rel := e.Release("everest", "everest", 1)
	require.NotNil(t, rel, "from the record Secret")
	assert.Equal(t, "everest-db-namespace", rel.Chart.Metadata.Name)
	require.NotNil(t, e.Release("everest", "everest", 9), "from the release, by its file name")
	require.Len(t, e.Platform, 2)
	assert.Equal(t, "Secret", e.Platform[1].GetKind(), "the kind of its directory")
	assert.Equal(t, "everest", e.Namespace("everest").GetLabels()["app.kubernetes.io/managed-by"])
	require.Len(t, e.Services, 1, "of the objects, only the Services")
	assert.Equal(t, "Service", e.Services[0].GetKind(), "the kind of its directory")

	_, err = ParseExport(Files{"releases/ns/name/v1.json": []byte(`{"kind":"ConfigMap"}`)})
	require.ErrorContains(t, err, "export/releases/ns/name/v1.json")
}

func TestLoadExport(t *testing.T) {
	t.Parallel()

	files := exportFiles(t)
	other := exportFiles(t)
	other["platform/configmap/everest-rbac.yaml"] = []byte("kind: ConfigMap\nmetadata:\n  name: everest-rbac\n")

	testCases := []struct {
		name     string
		stored   Files
		local    Files
		tamper   bool
		wantFrom string
		wantErr  string
	}{
		{name: "the cluster's", stored: files, wantFrom: "the cluster"},
		{name: "the work directory's", local: files, wantFrom: "export"},
		{name: "both, the same", stored: files, local: files, wantFrom: "the cluster (the work directory's copy is the same)"},
		{name: "both, different", stored: files, local: other, wantErr: "differs from the one in the cluster"},
		{name: "a file not what the manifest says", local: files, tamper: true, wantErr: "not what its manifest says"},
		{name: "none", wantErr: "no export of v1"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			blobs := state.NewBlobStore(f.c, sysNS)
			progress := state.NewStore(f.c, sysNS)
			if tc.stored != nil {
				_, err := export.Store(t.Context(), blobs, progress, newExport(tc.stored))
				require.NoError(t, err)
			}
			workdir := t.TempDir()
			if tc.local != nil {
				dir := filepath.Join(workdir, export.Dir)
				require.NoError(t, newExport(tc.local).WriteDir(dir))
				if tc.tamper {
					require.NoError(t, state.WriteFile(filepath.Join(dir, "namespaces", "everest.yaml"), []byte("kind: Namespace\nmetadata:\n  name: other\n")))
				}
			}
			p, err := progress.Load(t.Context())
			if err != nil {
				p = &state.Progress{}
			}
			e, from, err := LoadExport(t.Context(), blobs, progress, p, workdir)
			if tc.wantErr != "" {
				require.ErrorIs(t, err, report.ErrPrecondition)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, from, tc.wantFrom)
			assert.Len(t, e.Releases, 2)
		})
	}
}
