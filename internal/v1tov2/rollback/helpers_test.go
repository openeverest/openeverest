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
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	helmtime "helm.sh/helm/v3/pkg/time"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

const sysNS = v1test.SystemNamespace

// fixture is a cluster with a migration in progress, and the context of
// rollback's steps on it.
type fixture struct {
	c      client.Client
	sc     *steps.Context
	out    *bytes.Buffer
	writes *writes
}

// writes counts the requests that change the cluster, but those of the
// migration's own state.
type writes struct {
	mu sync.Mutex
	n  []string
}

func (w *writes) add(verb string, obj client.Object) {
	if obj.GetName() == state.ProgressName || obj.GetLabels()[state.BlobLabel] != "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n = append(w.n, verb+" "+obj.GetNamespace()+"/"+obj.GetName())
}

func (w *writes) list() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.n...)
}

// newFixture returns a fake cluster with objs, the system namespace, and
// the progress record of a migration whose switch started, with the
// ledger l.
func newFixture(t *testing.T, l *state.Ledger, objs ...client.Object) *fixture {
	t.Helper()
	sys := v1test.NewNamespace(sysNS, nil)
	sys.UID = "sys-uid"
	base := v1test.NewClient(t, nil, append(objs, sys, v1test.NewKubeSystem())...)
	w := &writes{}
	c := interceptor.NewClient(base, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if co := (&client.CreateOptions{}).ApplyOptions(opts); len(co.DryRun) > 0 && strings.HasSuffix(obj.GetObjectKind().GroupVersionKind().Group, v2GroupSuffix) {
				// The API server enforcing the freeze of the CRDs.
				return apierrors.NewInvalid(obj.GetObjectKind().GroupVersionKind().GroupKind(), obj.GetName(), field.ErrorList{field.Invalid(nil, obj, freezeMessage)})
			}
			w.add("create", obj)
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			w.add("update", obj)
			return c.Update(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
			w.add("patch", obj)
			return c.Patch(ctx, obj, p, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			w.add("delete", obj)
			return c.Delete(ctx, obj, opts...)
		},
	})
	progress := state.NewStore(c, sysNS)
	_, err := progress.Update(t.Context(), func(p *state.Progress) error {
		p.Phase(state.PhaseSwitch).State = state.StepFailed
		return nil
	})
	require.NoError(t, err)
	ls := state.NewLedgerStore(state.NewBlobStore(c, sysNS), progress, "")
	if l == nil {
		l = &state.Ledger{}
	}
	require.NoError(t, ls.Save(t.Context(), l))
	out := &bytes.Buffer{}
	return &fixture{
		c:      c,
		sc:     &steps.Context{Client: c, Ledger: ls, Progress: progress, Out: steps.NewPrinter(out, false, nil), Scope: state.PhaseRollback},
		out:    out,
		writes: w,
	}
}

// get reads the object ref names, as unstructured.
func (f *fixture) get(t *testing.T, ref kube.ObjRef) *unstructured.Unstructured {
	t.Helper()
	u, err := kube.Get(t.Context(), f.c, ref.GroupVersionKind(), ref.Namespace, ref.Name)
	require.NoError(t, err)
	return u
}

// obj returns an unstructured object.
func obj(apiVersion, kind, namespace, name string, uid types.UID) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(namespace)
	u.SetName(name)
	u.SetUID(uid)
	return u
}

func ref(u *unstructured.Unstructured) kube.ObjRef {
	return kube.RefOf(u)
}

func secret(namespace, name string, uid types.UID, labels map[string]string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: uid, Labels: labels}}
}

// dbNamespaceRecord returns the record of the v1 DB namespace release of
// the fixtures: everest-db-namespace 1.17.1, as v1 everestctl installed it
// in the namespace everest.
func dbNamespaceRecord(t *testing.T) (*corev1.Secret, *release.Release) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "helmx", "testdata", "v1-db-namespace-record.json"))
	require.NoError(t, err)
	s := &corev1.Secret{}
	require.NoError(t, json.Unmarshal(b, s))
	s.ResourceVersion = ""
	rel, err := helmx.ReleaseFromRecord(s)
	require.NoError(t, err)
	return s, rel
}

// fakeHelm records what rollback asks of Helm.
type fakeHelm struct {
	calls     []string
	releases  map[string]*release.Release
	uninstall []helmx.UninstallOpts
}

func (h *fakeHelm) Install(_ context.Context, _ helmx.ChartSource, o helmx.InstallOpts) (*helmx.Result, error) {
	h.calls = append(h.calls, "install "+o.Namespace+"/"+o.Release)
	return &helmx.Result{}, nil
}

func (h *fakeHelm) Upgrade(_ context.Context, _ helmx.ChartSource, o helmx.InstallOpts) (*helmx.Result, error) {
	h.calls = append(h.calls, "upgrade "+o.Namespace+"/"+o.Release)
	return &helmx.Result{}, nil
}

func (h *fakeHelm) Uninstall(_ context.Context, namespace, name string, o helmx.UninstallOpts) error {
	h.calls = append(h.calls, "uninstall "+namespace+"/"+name)
	h.uninstall = append(h.uninstall, o)
	return nil
}

func (h *fakeHelm) Recover(_ context.Context, namespace, name string, _ []types.UID) (string, error) {
	h.calls = append(h.calls, "recover "+namespace+"/"+name)
	return "recovered", nil
}

func (h *fakeHelm) Get(namespace, name string) (*release.Release, error) {
	return h.releases[namespace+"/"+name], nil
}

func (h *fakeHelm) options(o Options) Options {
	o.Helm = func(*steps.Context) (HelmClient, error) { return h, nil }
	if o.SystemNamespace == "" {
		o.SystemNamespace = sysNS
	}
	if o.Export == nil {
		o.Export = &Export{}
	}
	if o.OLMSettle == 0 {
		o.OLMSettle = time.Nanosecond
	}
	return o
}

// recordSecret returns the record Secret of rel, as Helm's Secret driver
// writes it, with uid.
func recordSecret(t *testing.T, rel *release.Release, uid types.UID) *corev1.Secret {
	t.Helper()
	data, err := helmx.EncodeRecord(rel)
	require.NoError(t, err)
	status := release.StatusDeployed
	if rel.Info != nil {
		status = rel.Info.Status
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: rel.Namespace,
			Name:      helmx.RecordName(rel.Name, rel.Version),
			UID:       uid,
			Labels: map[string]string{
				"owner": "helm", "name": rel.Name, "status": string(status), "version": strconv.Itoa(rel.Version),
			},
		},
		Type: "helm.sh/release.v1",
		Data: map[string][]byte{"release": data},
	}
}

// newRelease returns revision of the release namespace/name of chart
// name chart at version, first deployed at first.
func newRelease(namespace, name string, revision int, status release.Status, chartName, version string, first time.Time) *release.Release {
	return &release.Release{
		Name:      name,
		Namespace: namespace,
		Version:   revision,
		Info:      &release.Info{Status: status, FirstDeployed: helmtime.Time{Time: first}},
		Chart:     &chart.Chart{Metadata: &chart.Metadata{Name: chartName, Version: version, AppVersion: version}},
	}
}
