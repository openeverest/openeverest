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

package helm

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
)

func TestHelm_RenderTemplates(t *testing.T) {
	t.Parallel()

	testNs := "test-ns"

	// initialise a mock configuration.
	cfg := action.Configuration{}
	err := cfg.Init(nil, testNs, "memory", nil)
	require.NoError(t, err)
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
	cfg.Capabilities = chartutil.DefaultCapabilities
	cfg.Log = func(_ string, _ ...any) {}

	installer := Installer{
		ReleaseName:      "test-release",
		ReleaseNamespace: testNs,
	}
	err = installer.Init("", ChartOptions{
		Directory: "../../../data/testchart",
		Version:   "0.1.0",
	})
	require.NoError(t, err)
	installer.cfg = &cfg

	ctx := context.Background()

	rendered, err := installer.RenderTemplates(ctx)
	require.NoError(t, err)

	allFiles := rendered.Strings()
	require.NoError(t, err)
	assert.Len(t, allFiles, 7)

	allFiles, err = rendered.GetUninstallManifests()
	require.NoError(t, err)
	assert.Len(t, allFiles, 7)

	crds, err := rendered.GetCRDs()
	require.NoError(t, err)
	assert.Len(t, crds, 2)
}

func TestHelm_RenderVendoredEverestChart(t *testing.T) {
	moduleDir, err := exec.Command(
		"go", "list", "-m", "-f", "{{.Dir}}",
		"github.com/openeverest/helm-charts/charts/everest",
	).Output()
	require.NoError(t, err)

	ch, err := loader.Load(strings.TrimSpace(string(moduleDir)))
	require.NoError(t, err)

	_, err = installDryRun(
		context.Background(),
		&action.Configuration{},
		ch,
		"everest",
		"everest-system",
		map[string]any{},
	)
	require.NoError(t, err)
}

func TestHelm_InstallOrUpgrade(t *testing.T) {
	t.Parallel()

	testNs := "test-ns"

	cfg := action.Configuration{}
	err := cfg.Init(nil, testNs, "memory", nil)
	require.NoError(t, err)
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
	cfg.Capabilities = chartutil.DefaultCapabilities
	cfg.Log = func(_ string, _ ...any) {}

	installer := Installer{
		ReleaseName:      "test-release",
		ReleaseNamespace: testNs,
	}
	err = installer.Init("", ChartOptions{
		Directory: "../../../data/testchart",
		Version:   "0.1.0",
	})
	require.NoError(t, err)
	installer.cfg = &cfg

	ctx := context.Background()

	require.NoError(t, installer.InstallOrUpgrade(ctx, UpgradeOptions{}))
	rel, err := installer.GetRelease()
	require.NoError(t, err)
	assert.Equal(t, 1, rel.Version)
	assert.Equal(t, "0.1.0", rel.Chart.Metadata.Version)

	// Stands in for a newer chart resolved from the repository by a subsequent upgrade.
	installer.chart.Metadata.Version = "0.2.0"

	require.NoError(t, installer.InstallOrUpgrade(ctx, UpgradeOptions{}))
	rel, err = installer.GetRelease()
	require.NoError(t, err)
	assert.Equal(t, 2, rel.Version)
	assert.Equal(t, "0.2.0", rel.Chart.Metadata.Version)
}

func TestTelemetryDisabled(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		values map[string]any
		want   bool
	}{
		{name: "not set", values: make(map[string]any), want: false},
		{name: "telemetry=false", values: map[string]any{"telemetry": false}, want: true},
		{name: "telemetry=true", values: map[string]any{"telemetry": true}, want: false},
		{name: "telemetry.enabled=false", values: map[string]any{"telemetry": map[string]any{"enabled": false}}, want: true},
		{name: "telemetry.enabled=true", values: map[string]any{"telemetry": map[string]any{"enabled": true}}, want: false},
		{name: "only telemetry.dryRun set", values: map[string]any{"telemetry": map[string]any{"dryRun": true}}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, TelemetryDisabled(tc.values))
		})
	}
}
