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
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/openeverest/openeverest/v2/internal/v1tov2/export"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// Files is the export of v1 as files, by their slash-separated path under
// export/, e.g. releases/everest-system/everest-system/v1.json.
type Files map[string][]byte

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
	// Services are the Services v1's releases render: switch hands the
	// server's over to v2 in place.
	Services []*unstructured.Unstructured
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
//	objects/<namespace>/core/service/<name>.yaml     a Service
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
	case parts[0] == export.ReleasesDir && len(parts) == 4 && strings.HasPrefix(parts[3], "v"):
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
	case parts[0] == export.PlatformDir && len(parts) == 3 && isYAML(parts[2]):
		u, err := decodeObject(data, parts[1])
		if err != nil {
			return err
		}
		e.Platform = append(e.Platform, u)
	case parts[0] == export.NamespacesDir && len(parts) == 2 && isYAML(parts[1]):
		u, err := decodeObject(data, "namespace")
		if err != nil {
			return err
		}
		e.Namespaces = append(e.Namespaces, u)
	case parts[0] == export.ObjectsDir && len(parts) == 5 && isYAML(parts[4]) &&
		name == export.ObjectPath(schemaV1(kindService), parts[1], strings.TrimSuffix(parts[4], path.Ext(parts[4]))):
		u, err := decodeObject(data, "service")
		if err != nil {
			return err
		}
		e.Services = append(e.Services, u)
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
			u.SetKind(kindNamespace)
		case "service":
			u.SetAPIVersion("v1")
			u.SetKind(kindService)
		default:
			return nil, fmt.Errorf("no kind, and %s says none", kind)
		}
	}
	if u.GetName() == "" {
		return nil, errors.New("no name")
	}
	return u, nil
}

// LoadExport returns the export of v1, read with export.Read: the copy
// prepare stored in the cluster, which needs no work directory, and the
// work directory's, which must then be the same; each checked against its
// manifest. Either alone is enough. It returns an error that wraps
// report.ErrPrecondition when there is none, when the two differ, or when
// one isn't what its manifest says.
func LoadExport(ctx context.Context, blobs *state.BlobStore, progress *state.Store, p *state.Progress, workdir string) (*Export, string, error) {
	dir := filepath.Join(workdir, export.Dir)
	e, err := export.Read(ctx, blobs, progress, workdir)
	switch {
	case errors.Is(err, export.ErrMismatch):
		hint := ""
		if _, serr := os.Stat(filepath.Join(dir, export.ManifestFile)); serr == nil && !p.Export.IsZero() {
			hint = fmt.Sprintf("; if the work directory is of another migration, pass the --workdir of this one, or move %s away to use the cluster's", dir)
		}
		return nil, "", fmt.Errorf("%w: %w%s", report.ErrPrecondition, err, hint)
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", fmt.Errorf("%w: no export of v1: neither the cluster nor %s holds one; prepare makes it", report.ErrPrecondition, dir)
	case err != nil:
		return nil, "", err
	}
	from := dir
	if !p.Export.IsZero() {
		from = "the cluster"
		if _, err := os.Stat(filepath.Join(dir, export.ManifestFile)); err == nil {
			from += " (the work directory's copy is the same)"
		}
	}
	parsed, err := ParseExport(e.Files)
	if err != nil {
		return nil, "", fmt.Errorf("%w: the export of v1 from %s can't be read: %w", report.ErrPrecondition, from, err)
	}
	return parsed, from, nil
}
