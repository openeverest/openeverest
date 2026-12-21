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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		"manifest.json":                                               []byte(`{"files":[]}`),
		"releases/everest/everest/v1.json":                            recJSON,
		"releases/everest/everest/v9.json":                            relJSON,
		"platform/secret/everest-accounts.yaml":                       []byte("metadata:\n  name: everest-accounts\n  namespace: everest-system\ndata:\n  users.yaml: djE=\n"),
		"platform/configmap/everest-rbac.yaml":                        []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-rbac\n  namespace: everest-system\n"),
		"namespaces/everest.yaml":                                     []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: everest\n  labels:\n    app.kubernetes.io/managed-by: everest\n"),
		"objects/everest/pxc.percona.com/PerconaXtraDBCluster/a.yaml": []byte("kind: PerconaXtraDBCluster\n"),
	}
}

func archive(t *testing.T, files Files, prefix string, gz bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	var tw *tar.Writer
	var zw *gzip.Writer
	if gz {
		zw = gzip.NewWriter(&buf)
		tw = tar.NewWriter(zw)
	} else {
		tw = tar.NewWriter(&buf)
	}
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: prefix, Typeflag: tar.TypeDir, Mode: 0o700}))
	for name, data := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: prefix + name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}))
		_, err := tw.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	if zw != nil {
		require.NoError(t, zw.Close())
	}
	return buf.Bytes()
}

func TestFilesFromArchive(t *testing.T) {
	t.Parallel()

	want := exportFiles(t)
	for _, tc := range []struct {
		prefix string
		gz     bool
	}{{"", false}, {"export/", true}, {"./export/", false}} {
		got, err := FilesFromArchive(archive(t, want, tc.prefix, tc.gz))
		require.NoError(t, err)
		assert.True(t, want.Equal(got), "prefix %q, gzip %v", tc.prefix, tc.gz)
	}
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

	_, err = ParseExport(Files{"releases/ns/name/v1.json": []byte(`{"kind":"ConfigMap"}`)})
	require.ErrorContains(t, err, "export/releases/ns/name/v1.json")
}

func TestLoadExport(t *testing.T) {
	t.Parallel()

	files := exportFiles(t)
	writeDir := func(t *testing.T, files Files) string {
		t.Helper()
		workdir := t.TempDir()
		for name, data := range files {
			require.NoError(t, state.WriteFile(filepath.Join(workdir, ExportDir, filepath.FromSlash(name)), data))
		}
		return workdir
	}
	other := exportFiles(t)
	other["platform/configmap/everest-rbac.yaml"] = []byte("kind: ConfigMap\nmetadata:\n  name: everest-rbac\n")

	testCases := []struct {
		name     string
		stored   Files
		local    Files
		wantFrom string
		wantErr  string
	}{
		{name: "the cluster's", stored: files, wantFrom: "the cluster"},
		{name: "the work directory's", local: files, wantFrom: "export"},
		{name: "both, the same", stored: files, local: files, wantFrom: "the cluster (the work directory's copy is the same)"},
		{name: "both, different", stored: files, local: other, wantErr: "differs from the one prepare stored"},
		{name: "none", wantErr: "no export of v1"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			blobs := state.NewBlobStore(f.c, sysNS)
			p := &state.Progress{}
			if tc.stored != nil {
				ref, err := blobs.Put(t.Context(), state.ExportBlob, archive(t, tc.stored, "export/", false))
				require.NoError(t, err)
				p.Export = ref
			}
			workdir := t.TempDir()
			if tc.local != nil {
				workdir = writeDir(t, tc.local)
			}
			e, from, err := LoadExport(t.Context(), blobs, p, workdir)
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
