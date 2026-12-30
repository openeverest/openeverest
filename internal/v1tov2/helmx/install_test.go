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

package helmx

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

// The environment of the subprocesses of crashChild.
const (
	namespaceEnv     = "V1TOV2_TEST_NAMESPACE"
	chartEnv         = "V1TOV2_TEST_CHART"
	takeOwnershipEnv = "V1TOV2_TEST_TAKE_OWNERSHIP"
	crashEnv         = steps.FaultEnv + "=crash-mid:switch/install-core:1"
)

// testChart writes a chart openeverest of ConfigMaps and a Secret, at
// version, to an archive, and returns its source.
func testChart(t *testing.T, version string) ChartSource {
	t.Helper()
	ch := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: CoreChart, Version: version, AppVersion: version, Type: "application"},
		Values:   map[string]any{"color": "blue"},
		Raw:      []*chart.File{{Name: chartutil.ValuesfileName, Data: []byte("color: blue\n")}},
		Templates: []*chart.File{
			{Name: "templates/a.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  color: {{ .Values.color }}\n")},
			{Name: "templates/b.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n")},
			{Name: "templates/accounts.yaml", Data: []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: everest-accounts\n")},
		},
	}
	path, err := chartutil.Save(ch, t.TempDir())
	require.NoError(t, err)
	sum, err := state.FileSHA256(path)
	require.NoError(t, err)
	return ChartSource{Archive: path, SHA256: sum}
}

func helmClient(t *testing.T, cfg *rest.Config) *Client {
	t.Helper()
	c, err := New(cfg, t.Logf)
	require.NoError(t, err)
	return c
}

func get(t *testing.T, c client.Client, obj client.Object, namespace, name string) error {
	t.Helper()
	return c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, obj)
}

func TestLoadArchive(t *testing.T) {
	t.Parallel()

	src := testChart(t, "2.0.0")
	ch, err := src.Load()
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", ch.Metadata.Version)

	src.SHA256 = "0000"
	_, err = src.Load()
	require.ErrorIs(t, err, state.ErrDigest)

	_, err = ChartSource{}.Load()
	require.Error(t, err)
	got, err := ChartSource{Chart: ch}.Load()
	require.NoError(t, err)
	assert.Same(t, ch, got)
}

func TestInstallUpgradeUninstall(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")

	opts := InstallOpts{
		Release:    "everest-system",
		Namespace:  ns,
		PostRender: Drop(Match{Kind: "Secret", Namespace: ns, Name: "everest-accounts"}),
	}
	res, err := h.Install(ctx, src, opts)
	require.NoError(t, err)
	assert.False(t, res.Upgraded)
	assert.Empty(t, res.Recovered)
	assert.Equal(t, 1, res.Record.Revision)
	assert.Equal(t, release.StatusDeployed.String(), res.Record.Status)
	assert.NotEmpty(t, res.Record.Secret.UID)

	cm := &corev1.ConfigMap{}
	require.NoError(t, get(t, c, cm, ns, "a"))
	assert.Equal(t, "blue", cm.Data["color"])
	assert.Equal(t, "Helm", cm.Labels["app.kubernetes.io/managed-by"])
	require.True(t, apierrors.IsNotFound(get(t, c, &corev1.Secret{}, ns, "everest-accounts")), "the post-renderer dropped it")

	// Installing again reapplies, with the new values.
	opts.Values = map[string]any{"color": "red"}
	res2, err := h.Install(ctx, src, opts)
	require.NoError(t, err)
	assert.True(t, res2.Upgraded)
	assert.Equal(t, 2, res2.Record.Revision)
	require.NoError(t, get(t, c, cm, ns, "a"))
	assert.Equal(t, "red", cm.Data["color"])

	_, err = h.Install(ctx, testChart(t, "2.0.1"), opts)
	require.ErrorContains(t, err, "of another chart than openeverest 2.0.1")

	err = h.Uninstall(ctx, ns, "everest-system", UninstallOpts{Recorded: []types.UID{"someone-else"}})
	require.ErrorIs(t, err, ErrNotOurs)
	require.NoError(t, get(t, c, cm, ns, "a"))

	require.NoError(t, h.Uninstall(ctx, ns, "everest-system", UninstallOpts{Recorded: []types.UID{res.Record.Secret.UID}}))
	require.True(t, apierrors.IsNotFound(get(t, c, cm, ns, "a")))
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	assert.Empty(t, records)
	require.NoError(t, h.Uninstall(ctx, ns, "everest-system", UninstallOpts{}), "uninstalled already")
}

func TestV1ReleasesAreNeverUninstalled(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()

	res, err := h.Install(ctx, testChart(t, "1.17.1"), InstallOpts{Release: "everest-system", Namespace: ns})
	require.NoError(t, err)
	assert.True(t, res.Record.IsV1())
	err = h.Uninstall(ctx, ns, "everest-system", UninstallOpts{Recorded: []types.UID{res.Record.Secret.UID}})
	require.ErrorIs(t, err, ErrNotOurs)
	assert.Contains(t, err.Error(), "v1 releases are never uninstalled")
	require.NoError(t, get(t, c, &corev1.ConfigMap{}, ns, "a"))
}

// crashChild runs a Helm action in a subprocess, through a transport that
// crashes after its first write: the record of the revision, pending.
func crashChild(t *testing.T, upgrade bool) {
	t.Helper()
	cfg := kubetest.Config(t)
	faults, err := steps.FaultsFromEnv()
	require.NoError(t, err)
	tr := steps.NewTransport(faults, nil, os.Exit, os.Stderr)
	h := helmClient(t, tr.Wrap(cfg))
	src := ChartSource{Archive: os.Getenv(chartEnv), Unverified: true}
	o := InstallOpts{
		Release: "everest-system", Namespace: os.Getenv(namespaceEnv), Values: map[string]any{"color": "green"},
		TakeOwnership: os.Getenv(takeOwnershipEnv) != "",
	}
	tr.SetStep("switch/install-core")
	if upgrade {
		_, err = h.Upgrade(t.Context(), src, o)
	} else {
		_, err = h.Install(t.Context(), src, o)
	}
	t.Fatalf("the fault didn't crash: %v", err)
}

func TestRecoverPendingInstall(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, false)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")

	code, out := kubetest.Subprocess(t, cfg,
		crashEnv, namespaceEnv+"="+ns, chartEnv+"="+src.Archive,
	)
	require.Equal(t, steps.ExitCrash, code, out)
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, release.StatusPendingInstall.String(), records[0].Status)

	// A pending release this migration recorded is not guessed about, nor
	// is one whose chart Recover isn't told.
	_, err = h.Recover(ctx, ns, "everest-system", UIDs(records))
	require.ErrorIs(t, err, ErrNotOurs)
	_, err = h.Recover(ctx, ns, "everest-system", nil)
	require.ErrorIs(t, err, ErrNotOurs)
	// Nor one of another chart version than the one installed.
	_, err = h.Install(ctx, testChart(t, "2.0.1"), InstallOpts{Release: "everest-system", Namespace: ns})
	require.ErrorIs(t, err, ErrNotOurs)
	assert.Contains(t, err.Error(), "of chart openeverest 2.0.0, which isn't the chart being installed")

	res, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.NoError(t, err)
	assert.Contains(t, res.Recovered, "uninstalled the pending-install release")
	assert.False(t, res.Upgraded)
	assert.Equal(t, release.StatusDeployed.String(), res.Record.Status)
	require.NoError(t, get(t, c, &corev1.ConfigMap{}, ns, "b"))
}

func TestRecoverPendingUpgrade(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, true)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")

	first, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.NoError(t, err)
	code, out := kubetest.Subprocess(t, cfg,
		crashEnv, namespaceEnv+"="+ns, chartEnv+"="+src.Archive,
	)
	require.Equal(t, steps.ExitCrash, code, out)
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, release.StatusPendingUpgrade.String(), records[1].Status)

	res, err := h.Install(ctx, src, InstallOpts{
		Release: "everest-system", Namespace: ns, Recorded: []types.UID{first.Record.Secret.UID},
		Values: map[string]any{"color": "green"},
	})
	require.NoError(t, err)
	assert.Contains(t, res.Recovered, "marked the pending-upgrade release")
	assert.True(t, res.Upgraded)
	assert.Equal(t, 3, res.Record.Revision)
	cm := &corev1.ConfigMap{}
	require.NoError(t, get(t, c, cm, ns, "a"))
	assert.Equal(t, "green", cm.Data["color"])
}

func TestRecoverNothing(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)

	done, err := h.Recover(t.Context(), ns, "nothing", nil)
	require.NoError(t, err)
	assert.Empty(t, done)
}

// v1Leftover is a ConfigMap b, as v1 would leave it: with the ownership
// metadata of the release everest-system in ns, which v2's shares.
func v1Leftover(ns string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   ns,
			Name:        "b",
			Labels:      map[string]string{"app.kubernetes.io/managed-by": "Helm"},
			Annotations: map[string]string{"meta.helm.sh/release-name": "everest-system", "meta.helm.sh/release-namespace": ns},
		},
		Data: map[string]string{"precious": "v1 data"},
	}
}

func requireLeftover(t *testing.T, c client.Client, ns string, uid types.UID) {
	t.Helper()
	got := &corev1.ConfigMap{}
	require.NoError(t, get(t, c, got, ns, "b"), "the object that predates the release survives")
	assert.Equal(t, uid, got.UID)
	assert.Equal(t, "v1 data", got.Data["precious"])
}

func TestInstallRefusesExistingObjects(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, false)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")
	leftover := v1Leftover(ns)
	require.NoError(t, c.Create(ctx, leftover))

	_, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.ErrorIs(t, err, ErrObjectsExist)
	assert.Contains(t, err.Error(), "ConfigMap "+ns+"/b")
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	assert.Empty(t, records, "the refusal comes before Helm writes the release record")
	requireLeftover(t, c, ns, leftover.UID)

	// The fault of the review: crash-mid at install-core, then Recover. The
	// install refuses before its first write, so nothing crashes and there
	// is nothing to recover.
	code, out := kubetest.Subprocess(t, cfg, crashEnv, namespaceEnv+"="+ns, chartEnv+"="+src.Archive)
	require.NotEqual(t, steps.ExitCrash, code, out)
	assert.Contains(t, out, ErrObjectsExist.Error())
	done, err := h.Recover(ctx, ns, "everest-system", nil)
	require.NoError(t, err)
	assert.Empty(t, done)
	requireLeftover(t, c, ns, leftover.UID)
	// With TakeOwnership, as rollback's reinstall of v1, the caller adopts
	// what exists.
	res, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns, TakeOwnership: true})
	require.NoError(t, err)
	assert.Equal(t, release.StatusDeployed.String(), res.Record.Status)
	got := &corev1.ConfigMap{}
	require.NoError(t, get(t, c, got, ns, "b"))
	assert.Equal(t, leftover.UID, got.UID, "adopted, not replaced")
}

func TestRecoverNeverDeletesWhatPredatesTheRelease(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, false)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")
	leftover := v1Leftover(ns)
	require.NoError(t, c.Create(ctx, leftover))

	// An install that takes ownership, as rollback's does, crashes once its
	// pending record is written: its manifest holds b, which it didn't
	// create.
	code, out := kubetest.Subprocess(t, cfg, crashEnv, namespaceEnv+"="+ns, chartEnv+"="+src.Archive, takeOwnershipEnv+"=1")
	require.Equal(t, steps.ExitCrash, code, out)
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, release.StatusPendingInstall.String(), records[0].Status)

	_, err = h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.ErrorIs(t, err, ErrNotOurs)
	assert.Contains(t, err.Error(), "ConfigMap "+ns+"/b")
	requireLeftover(t, c, ns, leftover.UID)
}

func TestRecoverV1PendingInstall(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, false)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	v1 := testChart(t, "1.17.1")

	// Rollback's reinstall of v1 crashes once its pending record is
	// written.
	code, out := kubetest.Subprocess(t, cfg, crashEnv, namespaceEnv+"="+ns, chartEnv+"="+v1.Archive, takeOwnershipEnv+"=1")
	require.Equal(t, steps.ExitCrash, code, out)

	done, err := h.Recover(ctx, ns, "everest-system", nil)
	require.NoError(t, err)
	assert.Contains(t, done, "marked the pending-install release")
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 1, "a v1 release is never uninstalled")
	assert.Equal(t, release.StatusFailed.String(), records[0].Status)

	// So rollback resumes: the reinstall upgrades it.
	res, err := h.Install(ctx, v1, InstallOpts{Release: "everest-system", Namespace: ns, TakeOwnership: true})
	require.NoError(t, err)
	assert.True(t, res.Upgraded)
	assert.Equal(t, release.StatusDeployed.String(), res.Record.Status)
	require.NoError(t, get(t, c, &corev1.ConfigMap{}, ns, "a"))
}

func TestRecoverKeepsAReleaseThatDeployed(t *testing.T) {
	t.Parallel()
	if kubetest.IsSubprocess(t) {
		crashChild(t, true)
	}
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	src := testChart(t, "2.0.0")

	_, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.NoError(t, err)
	code, out := kubetest.Subprocess(t, cfg, crashEnv, namespaceEnv+"="+ns, chartEnv+"="+src.Archive)
	require.Equal(t, steps.ExitCrash, code, out)
	done, err := h.Recover(ctx, ns, "everest-system", nil)
	require.NoError(t, err)
	assert.Contains(t, done, "marked the pending-upgrade release")

	// Its last revision failed, and nothing is recorded: it is upgraded,
	// never uninstalled, since a revision of it deployed.
	res, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.NoError(t, err)
	assert.Empty(t, res.Recovered)
	assert.True(t, res.Upgraded)
	assert.Equal(t, 3, res.Record.Revision)
	require.NoError(t, get(t, c, &corev1.ConfigMap{}, ns, "a"))
}

// Recovery never deletes a Namespace, CRD or PVC, even one the
// interrupted install created itself: deleting it deletes what it holds.
func TestRecoverNeverDeletesProtectedKinds(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)
	h := helmClient(t, cfg)
	ctx := t.Context()
	extra := ns + "-extra"
	ch := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: CoreChart, Version: "2.0.0", AppVersion: "2.0.0", Type: "application"},
		Templates: []*chart.File{
			{Name: "templates/ns.yaml", Data: []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: " + extra + "\n")},
			{Name: "templates/pvc.yaml", Data: []byte("apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: data\n" +
				"spec:\n  accessModes: [ReadWriteOnce]\n  resources:\n    requests:\n      storage: 1Gi\n")},
			{Name: "templates/crd.yaml", Data: []byte("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n" +
				"  name: widgets." + extra + ".example.com\nspec:\n  group: " + extra + ".example.com\n  scope: Namespaced\n" +
				"  names: {plural: widgets, singular: widget, kind: Widget}\n" +
				"  versions: [{name: v1, served: true, storage: true, schema: {openAPIV3Schema: {type: object}}}]\n")},
		},
	}
	src := ChartSource{Chart: ch}

	// The PVC never binds in envtest, so the install fails once it created
	// everything, its release left failed.
	_, err := h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns, Wait: true, Timeout: 3 * time.Second})
	require.Error(t, err)
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, release.StatusFailed.String(), records[0].Status)

	_, err = h.Install(ctx, src, InstallOpts{Release: "everest-system", Namespace: ns})
	require.ErrorIs(t, err, ErrNotOurs)
	for _, kind := range []string{"Namespace " + extra, "PersistentVolumeClaim " + ns + "/data", "CustomResourceDefinition widgets." + extra} {
		assert.Contains(t, err.Error(), kind)
	}
	got := &corev1.Namespace{}
	require.NoError(t, get(t, c, got, "", extra))
	assert.Nil(t, got.DeletionTimestamp)
	pvc := &corev1.PersistentVolumeClaim{}
	require.NoError(t, get(t, c, pvc, ns, "data"))
	assert.Nil(t, pvc.DeletionTimestamp)
	crd := &unstructured.Unstructured{}
	crd.SetGroupVersionKind(apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition"))
	require.NoError(t, get(t, c, crd, "", "widgets."+extra+".example.com"))
	assert.Nil(t, crd.GetDeletionTimestamp())
}
