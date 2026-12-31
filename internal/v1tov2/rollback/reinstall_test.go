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
	"crypto/rand"
	"encoding/base64"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// render renders ch with values as Helm's install does, and returns the
// manifests and the hooks.
func render(t *testing.T, ch *chart.Chart, values map[string]any, rel *release.Release) ([]*unstructured.Unstructured, []*release.Hook) {
	t.Helper()
	require.NoError(t, chartutil.ProcessDependenciesWithMerge(ch, values))
	vals, err := chartutil.ToRenderValues(ch, values, chartutil.ReleaseOptions{Name: rel.Name, Namespace: rel.Namespace, IsInstall: true}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(ch, vals)
	require.NoError(t, err)
	hooks, manifests, err := releaseutil.SortManifests(files, chartutil.DefaultCapabilities.APIVersions, releaseutil.InstallOrder)
	require.NoError(t, err)
	var b strings.Builder
	for _, m := range manifests {
		b.WriteString("---\n" + m.Content + "\n")
	}
	objs, err := helmx.DecodeManifest(b.String())
	require.NoError(t, err)
	return objs, hooks
}

// TestReplayChartRendersTheRecord renders the chart replayChart builds
// from a real v1 record: exactly the manifest and the hooks the record
// holds, though the record lacks the subchart common that the chart's own
// templates need.
func TestReplayChartRendersTheRecord(t *testing.T) {
	t.Parallel()

	_, rel := dbNamespaceRecord(t)
	vals, err := chartutil.ToRenderValues(rel.Chart, rel.Config, chartutil.ReleaseOptions{Name: rel.Name, Namespace: rel.Namespace}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	_, err = engine.Render(rel.Chart, vals)
	require.Error(t, err, "the record's own chart doesn't render without its subcharts")

	ch, err := replayChart(rel)
	require.NoError(t, err)
	assert.Equal(t, rel.Chart.Metadata.Name, ch.Metadata.Name)
	assert.Equal(t, rel.Chart.Metadata.Version, ch.Metadata.Version)
	got, hooks := render(t, ch, rel.Config, rel)
	want, err := helmx.DecodeManifest(rel.Manifest)
	require.NoError(t, err)
	assert.ElementsMatch(t, want, got)
	require.Len(t, hooks, len(rel.Hooks))
	for i, h := range hooks {
		assert.Equal(t, rel.Hooks[i].Name, h.Name)
		assert.Equal(t, rel.Hooks[i].Events, h.Events)
	}

	// A release a rollback reinstalled is replayed again by the next
	// rollback: its chart doesn't grow.
	again := *rel
	again.Chart = ch
	ch2, err := replayChart(&again)
	require.NoError(t, err)
	assert.Equal(t, ch.Files, ch2.Files, "the replay of a replay holds one copy of the manifest")
	assert.Equal(t, ch.Templates, ch2.Templates)
}

func TestPostRenderer(t *testing.T) {
	t.Parallel()

	_, rel := dbNamespaceRecord(t)
	// Helm runs no post-renderer on hooks: v1 renders its Subscriptions
	// in the manifest, so the post-renderer sees them.
	for _, h := range rel.Hooks {
		assert.NotEqual(t, "Subscription", h.Kind, "the Subscription %s is a hook: the post-renderer can't set its startingCSV", h.Name)
	}
	subscriptions := 0
	accounts := obj("v1", "Secret", sysNS, "everest-accounts", "a-1")
	r := &rollback{o: Options{SystemNamespace: sysNS, Export: &Export{Platform: []*unstructured.Unstructured{accounts}}}}
	pr, err := r.postRenderer(t.Context(), newFixture(t, nil).sc, rel, map[string]string{"everest/percona-xtradb-cluster-operator": "percona-xtradb-cluster-operator.v1.18.0"})
	require.NoError(t, err)
	out, err := pr.Run(bytes.NewBufferString(rel.Manifest))
	require.NoError(t, err, "a platform object the release doesn't render is left out")
	objs, err := helmx.DecodeManifest(out.String())
	require.NoError(t, err)
	for _, o := range objs {
		if o.GetKind() != "Subscription" {
			continue
		}
		subscriptions++
		csv, _, _ := unstructured.NestedString(o.Object, "spec", "startingCSV")
		approval, _, _ := unstructured.NestedString(o.Object, "spec", "installPlanApproval")
		assert.Equal(t, "Manual", approval)
		if o.GetName() == "percona-xtradb-cluster-operator" {
			assert.Equal(t, "percona-xtradb-cluster-operator.v1.18.0", csv)
		} else {
			assert.Empty(t, csv)
		}
	}
	assert.Equal(t, 3, subscriptions, "the record renders a Subscription per engine")
}

func TestReinstallV1Paths(t *testing.T) {
	t.Parallel()

	recSecret, rel := dbNamespaceRecord(t)
	rr := state.ReleaseRecord{
		Name: rel.Name, Namespace: rel.Namespace, Revision: rel.Version, Chart: helmx.DBNamespaceChart, Version: "1.17.1",
		Records: []kube.ObjRef{{APIVersion: "v1", Kind: "Secret", Namespace: rel.Namespace, Name: recSecret.Name, UID: recSecret.UID}},
	}
	exp := &Export{Releases: []*release.Release{rel}}
	operator := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: "everest-operator", UID: "op-1"},
		Spec:       appsv1.DeploymentSpec{Replicas: new(int32)},
	}
	l := &state.Ledger{
		V1Releases: []state.ReleaseRecord{rr},
		Workloads:  []state.WorkloadRecord{{ObjRef: kube.ObjRef{APIVersion: "apps/v1", Kind: "Deployment", Namespace: sysNS, Name: "everest-operator", UID: "op-1"}, Replicas: 1}},
	}
	manifest, err := helmx.DecodeManifest(rel.Manifest)
	require.NoError(t, err)
	everything := func() []client.Object {
		objs := make([]client.Object, 0, 1+len(manifest))
		objs = append(objs, operator.DeepCopy())
		for _, o := range manifest {
			objs = append(objs, o.DeepCopy())
		}
		return objs
	}
	pending := *rel
	pending.Version = 2
	pending.Info = &release.Info{Status: release.StatusPendingUpgrade}
	v2 := newRelease(rel.Namespace, rel.Name, 2, release.StatusDeployed, helmx.CoreChart, "2.0.0", time.Now())

	testCases := []struct {
		name      string
		objs      []client.Object
		wantCalls []string
		wantErr   string
		wantGone  string
		// wantReplicas are the operator's replicas after, 1 when nil.
		wantReplicas *int32
	}{
		{name: "record intact, objects intact", objs: append(everything(), recSecret.DeepCopy())},
		{name: "record intact, a Subscription gone", objs: append(everything()[:3], recSecret.DeepCopy()), wantCalls: []string{"upgrade everest/everest"}},
		{name: "record gone", objs: everything(), wantCalls: []string{"install everest/everest"}},
		{
			name:      "a pending record an interrupted rollback left",
			objs:      append(everything()[:3], recSecret.DeepCopy(), recordSecret(t, &pending, "pending-1")),
			wantCalls: []string{"upgrade everest/everest"},
			wantGone:  helmx.RecordName(rel.Name, 2),
		},
		{name: "a v2 release of the name", objs: []client.Object{recordSecret(t, v2, "v2-1")}, wantErr: "not v1's"},
		{
			// The install created the Deployment again, at the manifest's
			// replicas: it gets the recorded ones too.
			name: "record gone, the Deployment created again",
			objs: append(everything()[1:], recreated(operator, map[string]string{
				helmReleaseNameAnnotation: rel.Name, helmReleaseNamespaceAnnotation: rel.Namespace,
			})),
			wantCalls: []string{"install everest/everest"},
		},
		{
			name:         "another Deployment of the name, not v1's",
			objs:         append(everything()[1:], recreated(operator, nil)),
			wantCalls:    []string{"install everest/everest"},
			wantReplicas: new(int32),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, l, tc.objs...)
			h := &fakeHelm{}
			err := stepByID(t, h.options(Options{Export: exp}), StepReinstallV1)(t.Context(), f)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantCalls, h.calls)
			d := &appsv1.Deployment{}
			require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(operator), d))
			want := int32(1)
			if tc.wantReplicas != nil {
				want = *tc.wantReplicas
			}
			assert.Equal(t, want, *d.Spec.Replicas, "scaled back")
			if tc.wantGone != "" {
				assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKey{Namespace: rel.Namespace, Name: tc.wantGone}, &corev1.Secret{})))
			}
		})
	}
}

func TestCheckRecordSize(t *testing.T) {
	t.Parallel()

	_, rel := dbNamespaceRecord(t)
	ch, err := replayChart(rel)
	require.NoError(t, err)
	require.NoError(t, checkRecordSize(rel, ch))

	big := make([]byte, 2<<20)
	_, err = rand.Read(big) // incompressible
	require.NoError(t, err)
	ch.Files = append(ch.Files, &chart.File{Name: "big.bin", Data: big})
	err = checkRecordSize(rel, ch)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than the 960 KiB a Secret holds")
}

// TestPostRendererKeepsChangedData: the reinstall writes v1's metadata
// back to a platform Secret switch kept, and keeps its data, which changed
// under v2.
func TestPostRendererKeepsChangedData(t *testing.T) {
	t.Parallel()

	exported := obj("v1", "Secret", sysNS, "everest-accounts", "a-1")
	exported.SetLabels(map[string]string{managedByLabel: "Helm"})
	exported.SetAnnotations(map[string]string{helmReleaseNameAnnotation: "everest-system", helmReleaseNamespaceAnnotation: sysNS})
	exported.Object["data"] = map[string]any{"users.yaml": "djE="} // v1
	live := secret(sysNS, "everest-accounts", "a-1", nil)
	live.Annotations = map[string]string{resourcePolicyAnnotation: "keep"}
	live.Data = map[string][]byte{"users.yaml": []byte("changed in v2")}
	rel := &release.Release{Name: "everest-system", Namespace: sysNS, Manifest: "---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: everest-accounts\n  namespace: " + sysNS + "\ndata:\n  users.yaml: Y2hhcnQ=\n"}

	r := &rollback{o: Options{SystemNamespace: sysNS, Export: &Export{Platform: []*unstructured.Unstructured{exported}}}}
	pr, err := r.postRenderer(t.Context(), newFixture(t, nil, live).sc, rel, nil)
	require.NoError(t, err)
	out, err := pr.Run(bytes.NewBufferString(rel.Manifest))
	require.NoError(t, err)
	objs, err := helmx.DecodeManifest(out.String())
	require.NoError(t, err)
	require.Len(t, objs, 1)
	data, _, _ := unstructured.NestedString(objs[0].Object, "data", "users.yaml")
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("changed in v2")), data)
	assert.Equal(t, exported.GetAnnotations(), objs[0].GetAnnotations())
	assert.Equal(t, exported.GetLabels(), objs[0].GetLabels())
	assert.Empty(t, objs[0].GetUID())
}

// recreated returns d created again: another UID, with annotations.
func recreated(d *appsv1.Deployment, annotations map[string]string) *appsv1.Deployment {
	c := d.DeepCopy()
	c.UID = "recreated"
	c.Annotations = annotations
	return c
}

// libraryChart returns a chart of version, with a library subchart whose
// helper its template uses, as v1's charts use common.
func libraryChart(version string) *chart.Chart {
	lib := &chart.Chart{
		Metadata:  &chart.Metadata{APIVersion: chart.APIVersionV2, Name: "common", Version: "0.0.1", Type: "library"},
		Templates: []*chart.File{{Name: "templates/_helpers.tpl", Data: []byte(`{{- define "common.color" -}}{{ .Values.color }}{{- end -}}`)}},
	}
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2, Name: helmx.CoreChart, Version: version, AppVersion: version, Type: "application",
			Dependencies: []*chart.Dependency{{Name: "common", Version: "0.0.1"}},
		},
		Values: map[string]any{"color": "blue"},
		Templates: []*chart.File{
			{Name: "templates/a.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  color: {{ include \"common.color\" . }}\n")},
			{Name: "templates/server.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-accounts\ndata:\n  users: chart\n")},
			{Name: "templates/hook.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hook\n  annotations:\n    helm.sh/hook: post-install,post-upgrade\ndata: {}\n")},
		},
	}
	ch.AddDependency(lib)
	return ch
}

// TestReinstallFromRecord installs a v1-like release with Helm, then has
// switch's two ways of taking it apart undone by reinstall-v1, against an
// API server: objects deleted with the record kept (freeze-v1,
// remove-olm), then the record and the objects deleted (remove-v1-release),
// and an install interrupted by a crash.
func TestReinstallFromRecord(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	ctx := t.Context()
	h, err := helmx.New(cfg, t.Logf)
	require.NoError(t, err)

	res, err := h.Install(ctx, helmx.ChartSource{Chart: libraryChart("1.17.1")}, helmx.InstallOpts{Release: "everest-system", Namespace: ns, Values: map[string]any{"color": "red"}})
	require.NoError(t, err)
	recSecret := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: res.Record.Secret.Name}, recSecret))
	rel, err := helmx.ReleaseFromRecord(recSecret)
	require.NoError(t, err)
	require.Empty(t, rel.Chart.Dependencies(), "a record holds no subcharts")
	require.NoError(t, c.Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "hook"}}))

	accounts := obj("v1", "ConfigMap", ns, "everest-accounts", "")
	accounts.Object["data"] = map[string]any{"users": "v1's own"}
	l := &state.Ledger{V1Releases: []state.ReleaseRecord{{
		Name: rel.Name, Namespace: ns, Revision: rel.Version, Chart: helmx.CoreChart, Version: "1.17.1",
		Records: []kube.ObjRef{res.Record.Secret},
	}}}
	progress := state.NewStore(c, ns)
	ls := state.NewLedgerStore(state.NewBlobStore(c, ns), progress, "")
	require.NoError(t, ls.Save(ctx, l))
	var out bytes.Buffer
	sc := &steps.Context{Client: c, REST: cfg, Ledger: ls, Progress: progress, Out: steps.NewPrinter(&out, false, nil)}
	o := Options{SystemNamespace: ns, Export: &Export{Releases: []*release.Release{rel}, Platform: []*unstructured.Unstructured{accounts}}}
	run := stepByID(t, o, StepReinstallV1)
	reinstall := func() { require.NoError(t, run(ctx, &fixture{c: c, sc: sc, out: &out}), out.String()) }
	cm := func(name string) *corev1.ConfigMap {
		got := &corev1.ConfigMap{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, got))
		return got
	}
	records := func() []helmx.Record {
		recs, err := helmx.Records(ctx, c, ns, "everest-system")
		require.NoError(t, err)
		return recs
	}

	// Nothing missing: nothing to do.
	reinstall()
	assert.Len(t, records(), 1)

	// The record kept, an object deleted: upgraded to itself.
	require.NoError(t, c.Delete(ctx, cm("a")))
	reinstall()
	assert.Equal(t, "red", cm("a").Data["color"])
	assert.Equal(t, "v1's own", cm("everest-accounts").Data["users"], "the exported platform object, not the chart's")
	assert.Len(t, records(), 2)
	assert.Contains(t, out.String(), "upgrade release "+ns+"/everest-system to itself, revision 2, to recreate ConfigMap a")

	// The record and the objects deleted, the platform object kept.
	for _, r := range records() {
		require.NoError(t, c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: r.Secret.Name}}))
	}
	require.NoError(t, c.Delete(ctx, cm("a")))
	stripped := cm("everest-accounts")
	stripped.Labels, stripped.Annotations = nil, nil
	require.NoError(t, c.Update(ctx, stripped))
	reinstall()
	recs := records()
	require.Len(t, recs, 1)
	assert.Equal(t, release.StatusDeployed.String(), recs[0].Status)
	assert.Equal(t, "1.17.1", recs[0].Version)
	assert.Equal(t, "red", cm("a").Data["color"])
	assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "hook"}, &corev1.ConfigMap{})), "hooks don't run")
	again, err := h.Get(ns, "everest-system")
	require.NoError(t, err)
	assert.Len(t, again.Hooks, 1, "but are recorded, as v1 had them")
	assert.Equal(t, map[string]any{"color": "red"}, again.Config)

	// Running again leaves the release reinstalled earlier.
	reinstall()
	assert.Len(t, records(), 1)
	assert.Contains(t, out.String(), "reinstalled earlier")

	// A crash in the middle of the install leaves a pending record: it is
	// deleted, and the install done again.
	pendingRel := *again
	pendingRel.Info = &release.Info{Status: release.StatusPendingInstall}
	require.NoError(t, c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: recs[0].Secret.Name}}))
	pendingSecret := recordSecret(t, &pendingRel, "")
	require.NoError(t, c.Create(ctx, pendingSecret))
	reinstall()
	recs = records()
	require.Len(t, recs, 1)
	assert.Equal(t, release.StatusDeployed.String(), recs[0].Status)
	assert.NotEqual(t, pendingSecret.UID, recs[0].Secret.UID)
}

// TestRemovePinsOwnership: removing a pin drops the provider's ownership
// of the field, and the parents the pin's apply created, so verify finds
// nothing left of it.
func TestRemovePinsOwnership(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ctx := t.Context()
	crd := &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "pxcs.pins.example.com"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "pins.example.com",
			Scope: apiextensionsv1.NamespaceScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: "pxcs", Singular: "pxc", Kind: "PXC", ListKind: "PXCList"},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: "v1", Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object",
					Properties: map[string]apiextensionsv1.JSONSchemaProps{"spec": {
						Type: "object",
						Properties: map[string]apiextensionsv1.JSONSchemaProps{
							"size":          {Type: "integer"},
							"initContainer": {Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{"image": {Type: "string"}}},
						},
					}},
				}},
			}},
		},
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(crd)
	require.NoError(t, err)
	ucrd := &unstructured.Unstructured{Object: m}
	ucrd.SetGroupVersionKind(apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition"))
	require.NoError(t, c.Create(ctx, ucrd))
	served := func() bool {
		return c.List(ctx, &unstructured.UnstructuredList{Object: map[string]any{"apiVersion": "pins.example.com/v1", "kind": "PXCList"}}) == nil
	}
	require.Eventually(t, served, 30*time.Second, 100*time.Millisecond)

	testCases := []struct {
		name, apiVersion, kind, field string
		base, pinned                  map[string]any
		want                          map[string]any
	}{
		{
			name: "a ConfigMap", apiVersion: "v1", kind: "ConfigMap", field: "/data/initImage",
			base:   map[string]any{"data": map[string]any{"size": "3"}},
			pinned: map[string]any{"data": map[string]any{"initImage": "percona/init:1"}},
			want:   map[string]any{"data": map[string]any{"size": "3"}},
		},
		{
			name: "a nested field of a custom resource", apiVersion: "pins.example.com/v1", kind: "PXC", field: "/spec/initContainer/image",
			base:   map[string]any{"spec": map[string]any{"size": int64(3)}},
			pinned: map[string]any{"spec": map[string]any{"initContainer": map[string]any{"image": "percona/init:1"}}},
			want:   map[string]any{"spec": map[string]any{"size": int64(3)}},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ns := kubetest.Namespace(t, c)
			u := obj(tc.apiVersion, tc.kind, ns, "cluster", "")
			maps.Copy(u.Object, tc.base)
			require.NoError(t, c.Create(ctx, u))
			pin := obj(tc.apiVersion, tc.kind, ns, "cluster", "")
			maps.Copy(pin.Object, tc.pinned)
			require.NoError(t, c.Apply(ctx, client.ApplyConfigurationFromUnstructured(pin), client.FieldOwner("provider-percona-xtradb-cluster"), client.ForceOwnership))

			l := &state.Ledger{Pins: []state.PinRecord{{
				Object: kube.ObjRef{APIVersion: tc.apiVersion, Kind: tc.kind, Namespace: ns, Name: "cluster", UID: u.GetUID()},
				Field:  tc.field, Image: "percona/init:1",
			}}}
			progress := state.NewStore(c, ns)
			ls := state.NewLedgerStore(state.NewBlobStore(c, ns), progress, "")
			require.NoError(t, ls.Save(ctx, l))
			var out bytes.Buffer
			sc := &steps.Context{Client: c, REST: cfg, Ledger: ls, Progress: progress, Out: steps.NewPrinter(&out, false, nil)}
			r := &rollback{o: Options{SystemNamespace: ns, Export: &Export{}}}
			require.ErrorIs(t, r.notRestored(ctx, sc, l), report.ErrVerification)
			require.NoError(t, stepByID(t, r.o, StepRemovePins)(ctx, &fixture{c: c, sc: sc, out: &out}), out.String())

			got, err := kube.Get(ctx, c, u.GroupVersionKind(), ns, "cluster")
			require.NoError(t, err)
			for k, v := range tc.want {
				assert.Equal(t, v, got.Object[k])
			}
			for _, mf := range got.GetManagedFields() {
				assert.NotEqual(t, "provider-percona-xtradb-cluster", mf.Manager, "the provider still owns %s", mf.FieldsV1)
			}
			require.NoError(t, r.notRestored(ctx, sc, l))
		})
	}
}

// TestWaitNamespacesDeleted: the reinstall waits while a namespace the
// release renders objects in is being deleted, and not otherwise.
func TestWaitNamespacesDeleted(t *testing.T) {
	t.Parallel()

	_, rel := dbNamespaceRecord(t)
	now := metav1.Now()
	terminating := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: rel.Namespace, DeletionTimestamp: &now, Finalizers: []string{"kubernetes"}}}

	f := newFixture(t, nil)
	require.NoError(t, waitNamespacesDeleted(t.Context(), f.sc, rel), "nothing is being deleted")

	f = newFixture(t, nil, terminating)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := waitNamespacesDeleted(ctx, f.sc, rel)
	require.Error(t, err)
	assert.Contains(t, f.out.String(), "the namespaces "+rel.Namespace+" to finish terminating")
}

// TestReinstallV1LabelsNamespaces: as the DB namespaces' hooks would,
// reinstall-v1 labels a namespace managed by everest again once the
// upgrade of the main release set the label to what it renders.
func TestReinstallV1LabelsNamespaces(t *testing.T) {
	t.Parallel()

	exported := obj("v1", kindNamespace, "", "everest", "ns-everest")
	exported.SetLabels(map[string]string{managedByLabel: "everest"})
	live := v1test.NewNamespace("everest", map[string]string{managedByLabel: "Helm"})
	f := newFixture(t, nil, live)
	o := (&fakeHelm{}).options(Options{Export: &Export{Namespaces: []*unstructured.Unstructured{exported}}})
	require.NoError(t, stepByID(t, o, StepReinstallV1)(t.Context(), f))
	got := &corev1.Namespace{}
	require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(live), got))
	assert.Equal(t, "everest", got.Labels[managedByLabel])
}
