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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// ExportDir is the directory of the export in the work directory.
const ExportDir = "export"

// Directories of the export that rollback reads.
const (
	releasesDir   = "releases"
	platformDir   = "platform"
	namespacesDir = "namespaces"
)

// Files is the export of v1 as files, by their slash-separated path under
// export/, e.g. releases/everest-system/everest-system/v1.json.
type Files map[string][]byte

// FilesFromDir reads the export from dir, the export/ directory of a work
// directory. It returns nil and no error when dir doesn't exist.
func FilesFromDir(dir string) (Files, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // no export in the work directory is no error: the cluster has one.
	}
	files := Files{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // the work directory the user chose.
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = b
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the export in %s: %w", dir, err)
	}
	return files, nil
}

// FilesFromArchive reads the export from the archive prepare stores in the
// cluster: a tar of the export tree, gzipped or not, whose paths may start
// with export/.
func FilesFromArchive(data []byte) (Files, error) {
	var r io.Reader = bytes.NewReader(data)
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("decompress the export: %w", err)
		}
		r = zr
	}
	files := Files{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the export archive: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(path.Clean(strings.TrimPrefix(h.Name, "./")), ExportDir+"/")
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("read %s of the export archive: %w", h.Name, err)
		}
		files[name] = b
	}
}

// Equal reports whether f and g hold the same files with the same content.
func (f Files) Equal(g Files) bool {
	return maps.EqualFunc(f, g, bytes.Equal)
}

// Export is what rollback reads of the export of v1 that prepare made.
type Export struct {
	// Releases are the revisions of the v1 Helm releases, decoded from
	// their record Secrets.
	Releases []*release.Release
	// Platform are the platform objects of the system namespace: the
	// Secrets and ConfigMaps of v1's server.
	Platform []*unstructured.Unstructured
	// Namespaces are the system and DB namespaces, and the other
	// namespaces the v1 releases render, with their metadata.
	Namespaces []*unstructured.Unstructured
}

// Release returns the revision of the release name in namespace, or nil.
func (e *Export) Release(namespace, name string, revision int) *release.Release {
	for _, r := range e.Releases {
		if r.Namespace == namespace && r.Name == name && r.Version == revision {
			return r
		}
	}
	return nil
}

// Namespace returns the namespace name, or nil.
func (e *Export) Namespace(name string) *unstructured.Unstructured {
	for _, ns := range e.Namespaces {
		if ns.GetName() == name {
			return ns
		}
	}
	return nil
}

// ParseExport decodes the parts of the export rollback needs:
//
//	releases/<namespace>/<release>/v<revision>.json  a record Secret, or the release it holds
//	platform/{secret,configmap}/<name>.yaml          a platform object
//	namespaces/<name>.yaml                           a namespace
func ParseExport(files Files) (*Export, error) {
	e := &Export{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := e.add(name, files[name]); err != nil {
			return nil, fmt.Errorf("export/%s: %w", name, err)
		}
	}
	return e, nil
}

// add adds the file name of the export to e, if rollback reads it.
func (e *Export) add(name string, data []byte) error {
	parts := strings.Split(name, "/")
	switch {
	case parts[0] == releasesDir && len(parts) == 4 && strings.HasPrefix(parts[3], "v"):
		rel, err := decodeRelease(data)
		if err != nil {
			return err
		}
		if rel.Namespace == "" {
			rel.Namespace = parts[1]
		}
		if rel.Version == 0 {
			rel.Version, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(parts[3], "v"), path.Ext(parts[3])))
		}
		e.Releases = append(e.Releases, rel)
	case parts[0] == platformDir && len(parts) == 3 && isYAML(parts[2]):
		u, err := decodeObject(data, parts[1])
		if err != nil {
			return err
		}
		e.Platform = append(e.Platform, u)
	case parts[0] == namespacesDir && len(parts) == 2 && isYAML(parts[1]):
		u, err := decodeObject(data, "namespace")
		if err != nil {
			return err
		}
		e.Namespaces = append(e.Namespaces, u)
	}
	return nil
}

func isYAML(name string) bool {
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".json")
}

// decodeRelease decodes a release record Secret, verbatim, or the release
// it holds, as JSON.
func decodeRelease(data []byte) (*release.Release, error) {
	var probe struct {
		Kind string `json:"kind"`
	}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if probe.Kind == "Secret" {
		s := &corev1.Secret{}
		if err := yaml.Unmarshal(data, s); err != nil {
			return nil, fmt.Errorf("decode Secret: %w", err)
		}
		return helmx.ReleaseFromRecord(s)
	}
	rel := &release.Release{}
	if err := json.Unmarshal(data, rel); err != nil {
		if err := yaml.Unmarshal(data, rel); err != nil {
			return nil, fmt.Errorf("decode release: %w", err)
		}
	}
	if rel.Name == "" || rel.Chart == nil || rel.Chart.Metadata == nil {
		return nil, errors.New("neither a Helm release record Secret nor a Helm release")
	}
	return rel, nil
}

// decodeObject decodes an object; kind, the lower-case kind of its
// directory, gives the apiVersion and kind an export written from typed
// objects may lack.
func decodeObject(data []byte, kind string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(data, &u.Object); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if u.GetKind() == "" {
		switch kind {
		case "secret":
			u.SetAPIVersion("v1")
			u.SetKind("Secret")
		case "configmap":
			u.SetAPIVersion("v1")
			u.SetKind("ConfigMap")
		case "namespace":
			u.SetAPIVersion("v1")
			u.SetKind("Namespace")
		default:
			return nil, fmt.Errorf("no kind, and %s says none", kind)
		}
	}
	if u.GetName() == "" {
		return nil, errors.New("no name")
	}
	return u, nil
}

// LoadExport returns the export of v1: the copy prepare stored in the
// cluster, which needs no work directory, and the work directory's, which
// must then be the same. Either alone is enough. It returns an error that
// wraps report.ErrPrecondition when there is none, or when the two differ.
func LoadExport(ctx context.Context, blobs *state.BlobStore, p *state.Progress, workdir string) (*Export, string, error) {
	local, err := FilesFromDir(filepath.Join(workdir, ExportDir))
	if err != nil {
		return nil, "", err
	}
	var stored Files
	if !p.Export.IsZero() {
		data, err := blobs.Get(ctx, p.Export)
		if err != nil {
			return nil, "", fmt.Errorf("read the export stored in the cluster: %w", err)
		}
		if stored, err = FilesFromArchive(data); err != nil {
			return nil, "", err
		}
	}
	var files Files
	var from string
	switch {
	case stored != nil && local != nil:
		if !stored.Equal(local) {
			return nil, "", fmt.Errorf("%w: the export in %s differs from the one prepare stored in the cluster: "+
				"it is of another migration; pass the --workdir of this one, or move %s away to use the cluster's",
				report.ErrPrecondition, filepath.Join(workdir, ExportDir), filepath.Join(workdir, ExportDir),
			)
		}
		files, from = stored, "the cluster (the work directory's copy is the same)"
	case stored != nil:
		files, from = stored, "the cluster"
	case local != nil:
		files, from = local, filepath.Join(workdir, ExportDir)
	default:
		return nil, "", fmt.Errorf("%w: no export of v1: neither the cluster nor %s holds one; prepare makes it", report.ErrPrecondition, filepath.Join(workdir, ExportDir))
	}
	e, err := ParseExport(files)
	if err != nil {
		return nil, "", fmt.Errorf("%w: the export of v1 from %s can't be read: %w", report.ErrPrecondition, from, err)
	}
	return e, from, nil
}
