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

// Package export writes the v1 state that a rollback, or an investigation,
// needs to a directory before anything changes, and reads it back: the
// records of the v1 Helm releases, the platform Secrets and ConfigMaps,
// the namespaces, and the v1, Percona and OLM objects, Secrets included.
//
// prepare writes it to the work directory and keeps a copy in the cluster,
// so that losing the work directory doesn't rule out a rollback. It holds
// credentials: the directory is readable by its owner only.
package export

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// Layout of the export directory.
const (
	// Dir is the export's directory in the work directory.
	Dir = "export"
	// ManifestFile lists the files of the export with their hashes.
	ManifestFile  = "manifest.json"
	ReleasesDir   = "releases"
	PlatformDir   = "platform"
	NamespacesDir = "namespaces"
	ObjectsDir    = "objects"
	// clusterScope stands for the namespace of cluster-scoped objects.
	clusterScope = "_cluster"
	// coreGroup stands for the group of the built-in core kinds.
	coreGroup = "core"
)

// SchemaVersion is the version of the export's format.
const SchemaVersion = 1

// ErrMismatch is the error of Read when the export in the work directory
// and the one in the cluster differ, or a file doesn't match the manifest.
var ErrMismatch = errors.New("the export is not what its manifest says")

// Manifest describes an export.
type Manifest struct {
	SchemaVersion int            `json:"schemaVersion"`
	Cluster       report.Cluster `json:"cluster"`
	// V1Version is the version of the v1 installation exported.
	V1Version string    `json:"v1Version"`
	CreatedAt time.Time `json:"createdAt"`
	// Files are every file of the export but the manifest, sorted by path.
	Files []File `json:"files"`
}

// File is a file of an export.
type File struct {
	// Path is slash-separated, relative to the export's directory.
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

// Input is what Write exports.
type Input struct {
	Cluster         report.Cluster
	V1Version       string
	SystemNamespace string
	// ServerTLSSecret is the Secret v1's server serves HTTPS with, "" for
	// none.
	ServerTLSSecret string
	// Ledger is the ledger prepare recorded.
	Ledger *state.Ledger
	// DBNamespaces are the namespaces v1 manages databases in.
	DBNamespaces []string
	Now          time.Time
}

// Export is an export read back.
type Export struct {
	Manifest Manifest
	// Files are the files of the export but the manifest, by path.
	Files map[string][]byte
}

// Write exports the v1 state in to dir, replacing what dir holds, in one
// step. It returns the export.
func Write(ctx context.Context, c client.Reader, dir string, in Input) (*Export, error) {
	w := &writer{c: c, in: in, files: make(map[string][]byte)}
	for _, step := range []func(context.Context) error{w.releases, w.platform, w.namespaces, w.objects} {
		if err := step(ctx); err != nil {
			return nil, err
		}
	}
	e := &Export{Files: w.files, Manifest: Manifest{
		SchemaVersion: SchemaVersion, Cluster: in.Cluster, V1Version: in.V1Version, CreatedAt: in.Now.UTC(),
	}}
	e.Manifest.Files = manifestFiles(w.files)
	if err := e.WriteDir(dir); err != nil {
		return nil, err
	}
	return e, nil
}

func manifestFiles(files map[string][]byte) []File {
	out := make([]File, 0, len(files))
	for p, data := range files {
		sum := sha256.Sum256(data)
		out = append(out, File{Path: p, SHA256: hex.EncodeToString(sum[:]), Size: len(data)})
	}
	slices.SortFunc(out, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
	return out
}

type writer struct {
	c     client.Reader
	in    Input
	files map[string][]byte
}

// put adds obj, without its managed fields, as YAML at p.
func (w *writer) put(p string, obj client.Object) error {
	obj.SetManagedFields(nil)
	b, err := yaml.Marshal(obj)
	if err != nil {
		return fmt.Errorf("encode %s: %w", p, err)
	}
	w.files[p] = b
	return nil
}

// releases exports every revision of every v1 release as its record
// Secret, verbatim: chart, values and manifest, from which a rollback
// installs v1 again without fetching a chart.
func (w *writer) releases(ctx context.Context) error {
	for _, r := range w.in.Ledger.V1Releases {
		for _, rec := range r.Records {
			var s corev1.Secret
			if err := w.c.Get(ctx, client.ObjectKey{Namespace: rec.Namespace, Name: rec.Name}, &s); err != nil {
				return fmt.Errorf("get the record %s of release %s/%s: %w", rec.Name, r.Namespace, r.Name, err)
			}
			s.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
			s.SetManagedFields(nil)
			b, err := json.MarshalIndent(&s, "", "  ")
			if err != nil {
				return fmt.Errorf("encode the record %s: %w", rec.Name, err)
			}
			rev := rec.Name[strings.LastIndex(rec.Name, ".")+1:]
			w.files[path.Join(ReleasesDir, r.Namespace, r.Name, rev+".json")] = b
		}
	}
	return nil
}

// platform exports the Secrets and ConfigMaps of the system namespace v2
// carries over.
func (w *writer) platform(ctx context.Context) error {
	ns := w.in.SystemNamespace
	for _, name := range PlatformSecrets(w.in.ServerTLSSecret) {
		var s corev1.Secret
		if err := w.get(ctx, ns, name, &s, "Secret"); err != nil {
			return err
		}
		if s.Name != "" {
			if err := w.put(path.Join(PlatformDir, "secret", name+".yaml"), &s); err != nil {
				return err
			}
		}
	}
	for _, name := range PlatformConfigMaps() {
		var cm corev1.ConfigMap
		if err := w.get(ctx, ns, name, &cm, "ConfigMap"); err != nil {
			return err
		}
		if cm.Name != "" {
			if err := w.put(path.Join(PlatformDir, "configmap", name+".yaml"), &cm); err != nil {
				return err
			}
		}
	}
	return nil
}

// PlatformSecrets returns the names of the platform Secrets of v1, with
// the server's TLS Secret tls when it isn't "".
func PlatformSecrets(tls string) []string {
	out := names.V1Platform("Secret")
	if tls != "" {
		out = append(out, tls)
	}
	return out
}

// PlatformConfigMaps returns the names of the platform ConfigMaps of v1.
func PlatformConfigMaps() []string {
	return names.V1Platform("ConfigMap")
}

// get reads the object name of namespace into obj, leaving it empty when
// it doesn't exist.
func (w *writer) get(ctx context.Context, namespace, name string, obj client.Object, kind string) error {
	err := w.c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get %s %s/%s: %w", kind, namespace, name, err)
	}
	obj.GetObjectKind().SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind(kind))
	return nil
}

// namespaces exports the system and DB namespaces, whose Helm ownership
// metadata a rollback puts back, and the others the v1 releases render.
func (w *writer) namespaces(ctx context.Context) error {
	namespaces := append([]string{w.in.SystemNamespace}, w.in.DBNamespaces...)
	namespaces = append(namespaces, w.rendered()...)
	slices.Sort(namespaces)
	for _, name := range slices.Compact(namespaces) {
		var ns corev1.Namespace
		if err := w.get(ctx, "", name, &ns, "Namespace"); err != nil {
			return err
		}
		if ns.Name != "" {
			if err := w.put(path.Join(NamespacesDir, name+".yaml"), &ns); err != nil {
				return err
			}
		}
	}
	return nil
}

// rendered returns the namespaces the v1 releases render, besides the
// system and DB namespaces.
func (w *writer) rendered() []string {
	var out []string
	for _, r := range w.in.Ledger.V1Releases {
		for _, o := range r.Objects {
			if o.Kind == "Namespace" && o.Name != w.in.SystemNamespace && !slices.Contains(w.in.DBNamespaces, o.Name) {
				out = append(out, o.Name)
			}
		}
	}
	return out
}

// objects exports the v1 objects, the Percona custom resources and their
// backups and restores, the Secrets and ConfigMaps of the DB namespaces,
// OLM's objects, v1's webhooks, APIServices and Deployments, and the
// Services v1's releases render in the system namespace: switch hands the
// server's over to v2 in place, and rollback gives it its metadata back.
func (w *writer) objects(ctx context.Context) error {
	l := w.in.Ledger
	refs := slices.Clone(l.V1Objects)
	refs = append(refs, l.Webhooks...)
	refs = append(refs, l.APIServices...)
	for _, rel := range l.V1Releases {
		for _, o := range rel.Objects {
			if o.Kind == "Service" && o.Namespace == w.in.SystemNamespace {
				refs = append(refs, o)
			}
		}
	}
	for _, wl := range l.Workloads {
		refs = append(refs, wl.ObjRef)
	}
	for _, rec := range l.OLM {
		refs = append(refs, rec.Deployments...)
	}
	for _, ref := range refs {
		u, err := kube.Get(ctx, w.c, ref.GroupVersionKind(), ref.Namespace, ref.Name)
		if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get %s: %w", ref, err)
		}
		if err := w.putObject(u); err != nil {
			return err
		}
	}

	var kinds []schema.GroupVersionKind
	for _, e := range inventory.Engines() {
		if gvk, ok := e.PerconaGVK(); ok {
			kinds = append(kinds, gvk)
		}
		kinds = append(kinds, ledger.PerconaOperationKinds(e)...)
	}
	kinds = append(kinds,
		ledger.SubscriptionGVK, ledger.ClusterServiceVersionGVK, ledger.InstallPlanGVK, ledger.OperatorGroupGVK,
		ledger.CatalogSourceGVK, corev1.SchemeGroupVersion.WithKind("Secret"), corev1.SchemeGroupVersion.WithKind("ConfigMap"),
	)
	for _, ns := range append(slices.Clone(w.in.DBNamespaces), w.rendered()...) {
		for _, gvk := range kinds {
			objs, err := kube.List(ctx, w.c, gvk, ns)
			if err != nil {
				return err
			}
			for i := range objs {
				if err := w.putObject(&objs[i]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (w *writer) putObject(u *unstructured.Unstructured) error {
	return w.put(ObjectPath(u.GroupVersionKind(), u.GetNamespace(), u.GetName()), u)
}

// ObjectPath returns the path in the export of the object of gvk named
// name in namespace, "" for a cluster-scoped one.
func ObjectPath(gvk schema.GroupVersionKind, namespace, name string) string {
	if namespace == "" {
		namespace = clusterScope
	}
	group := gvk.Group
	if group == "" {
		group = coreGroup
	}
	return path.Join(ObjectsDir, namespace, group, strings.ToLower(gvk.Kind), name+".yaml")
}

// WriteDir writes e to dir, replacing what dir holds, in one step.
func (e *Export) WriteDir(dir string) error {
	manifest, err := json.MarshalIndent(e.Manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the export's manifest: %w", err)
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, state.DirMode); err != nil {
		return fmt.Errorf("write the export: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, filepath.Base(dir)+".*")
	if err != nil {
		return fmt.Errorf("write the export: %w", err)
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // gone once renamed.
	for p, data := range e.Files {
		if err := state.WriteFile(filepath.Join(tmp, filepath.FromSlash(p)), data); err != nil {
			return fmt.Errorf("write the export: %w", err)
		}
	}
	if err := state.WriteFile(filepath.Join(tmp, ManifestFile), append(manifest, '\n')); err != nil {
		return fmt.Errorf("write the export: %w", err)
	}
	old := dir + ".old"
	_ = os.RemoveAll(old)
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace the export: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		return fmt.Errorf("replace the export: %w", err)
	}
	_ = os.RemoveAll(old)
	return nil
}

// ReadDir reads the export of dir and checks every file against its
// manifest. The error wraps fs.ErrNotExist when there is none.
func ReadDir(dir string) (*Export, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile)) //nolint:gosec // the work directory the user chose.
	if err != nil {
		return nil, fmt.Errorf("read the export: %w", err)
	}
	e := &Export{Files: make(map[string][]byte)}
	if err := json.Unmarshal(b, &e.Manifest); err != nil {
		return nil, fmt.Errorf("decode the export's manifest: %w", err)
	}
	for _, f := range e.Manifest.Files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path))) //nolint:gosec // listed in the manifest.
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMismatch, err)
		}
		e.Files[f.Path] = data
	}
	return e, e.Verify()
}

// Verify checks that the files of e are those of its manifest.
func (e *Export) Verify() error {
	if e.Manifest.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: schema version %d, this build reads %d", ErrMismatch, e.Manifest.SchemaVersion, SchemaVersion)
	}
	want := manifestFiles(e.Files)
	if len(want) != len(e.Manifest.Files) {
		return fmt.Errorf("%w: it has %d files, the manifest lists %d", ErrMismatch, len(want), len(e.Manifest.Files))
	}
	for i, f := range e.Manifest.Files {
		if want[i] != f {
			return fmt.Errorf("%w: %s", ErrMismatch, f.Path)
		}
	}
	return nil
}

// Equal reports whether e and o are the same export.
func (e *Export) Equal(o *Export) bool {
	if !e.Manifest.CreatedAt.Equal(o.Manifest.CreatedAt) || e.Manifest.Cluster != o.Manifest.Cluster ||
		e.Manifest.V1Version != o.Manifest.V1Version || len(e.Files) != len(o.Files) {
		return false
	}
	for p, data := range e.Files {
		if !bytes.Equal(data, o.Files[p]) {
			return false
		}
	}
	return true
}

// Object decodes the object of the export at p.
func (e *Export) Object(p string) (*unstructured.Unstructured, error) {
	data, ok := e.Files[p]
	if !ok {
		return nil, fmt.Errorf("the export has no %s: %w", p, fs.ErrNotExist)
	}
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(data, &u.Object); err != nil {
		return nil, fmt.Errorf("decode %s of the export: %w", p, err)
	}
	return u, nil
}
