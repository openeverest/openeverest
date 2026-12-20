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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

const namespaceEnv = "V1TOV2_TEST_NAMESPACE"

// testChart writes a chart openeverest of ConfigMaps and a Secret, at
// version, to an archive, and returns its source.
func testChart(t *testing.T, version string) ChartSource {
	t.Helper()
	ch := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: chart.APIVersionV2, Name: CoreChart, Version: version, Type: "application"},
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
	sum, err := planfile.FileSHA256(path)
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
	require.ErrorIs(t, err, planfile.ErrChartDigest)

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
	src := ChartSource{Archive: os.Getenv("V1TOV2_TEST_CHART")}
	o := InstallOpts{Release: "everest-system", Namespace: os.Getenv(namespaceEnv), Values: map[string]any{"color": "green"}}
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
		steps.FaultEnv+"=crash-mid:switch/install-core:1", namespaceEnv+"="+ns, "V1TOV2_TEST_CHART="+src.Archive,
	)
	require.Equal(t, steps.ExitCrash, code, out)
	records, err := h.RecordsOf(ctx, ns, "everest-system")
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, release.StatusPendingInstall.String(), records[0].Status)

	// A pending release this migration recorded is not guessed about.
	_, err = h.Recover(ctx, ns, "everest-system", UIDs(records))
	require.ErrorIs(t, err, ErrNotOurs)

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
		steps.FaultEnv+"=crash-mid:switch/install-core:1", namespaceEnv+"="+ns, "V1TOV2_TEST_CHART="+src.Archive,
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
