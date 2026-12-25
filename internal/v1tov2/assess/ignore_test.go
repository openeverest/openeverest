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

package assess

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestParseIgnored(t *testing.T) {
	t.Parallel()

	got, err := ParseIgnored([]string{"PMM2Monitoring", " PMM2Monitoring "})
	require.NoError(t, err)
	assert.Equal(t, []Code{PMM2Monitoring}, got)

	got, err = ParseIgnored(nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	// The blockers that guard the data and the hand-over never are
	// ignorable (DECISIONS U2), nor are codes that don't exist.
	for _, c := range []Code{SplitHorizonDNS, OperatorNotReady, NotReady, PerconaClusterMissing, NoRelease, BackupInProgress, "NoSuchCode"} {
		assert.False(t, Ignorable(c), c)
		_, err := ParseIgnored([]string{string(c)})
		require.ErrorIs(t, err, ErrNotIgnorable, c)
		assert.Contains(t, err.Error(), "those that may: NoMonitoringRelease, NoRecentBackup, PMM2Monitoring")
	}
	for _, c := range IgnorableCodes() {
		assert.True(t, Ignorable(c), c)
	}
}

func TestIgnoreBlocker(t *testing.T) {
	t.Parallel()

	objs := monitored(t, installation(t), "pxc", "percona/pmm-client:3", "pmmservertoken").
		set(t, "MonitoringConfig", "mig-pmm", "2.44.1", "status", "pmmServerVersion").
		set(t, "DatabaseCluster", "mig-psmdb", true, "spec", "paused")
	inv := discover(t, objs)

	a := Assess(&Input{Inventory: inv, ReleaseName: v1test.ReleaseName})
	require.True(t, a.Blocked)
	assert.Empty(t, a.Ignored())

	// Ignoring a code that isn't ignorable changes nothing.
	a = Assess(&Input{Inventory: inv, ReleaseName: v1test.ReleaseName, Ignore: []Code{PMM2Monitoring, Paused}})
	assert.True(t, a.Blocked, "Paused isn't ignorable")
	assert.Equal(t, []Code{PMM2Monitoring}, a.Ignored())
	assert.Equal(t, 1, a.Count(Blocker))
	assert.Equal(t, "1 blocker, 0 warnings; ignored: PMM2Monitoring", a.Counts())

	var b bytes.Buffer
	require.NoError(t, a.WriteTable(&b))
	assert.Contains(t, b.String(), "  ignored  PMM2Monitoring: ")

	// With the blocker that isn't ignorable gone, nothing blocks.
	inv = discover(t, objs.set(t, "DatabaseCluster", "mig-psmdb", false, "spec", "paused"))
	a = Assess(&Input{Inventory: inv, ReleaseName: v1test.ReleaseName, Ignore: []Code{PMM2Monitoring}})
	assert.False(t, a.Blocked)
	for _, d := range a.Databases {
		assert.False(t, d.Blocked, d.Key())
	}
}

func TestReleaseNotGiven(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		releases []*release.Release
		message  string
		remedy   string
	}{
		{
			name:    "none",
			message: "There is no Helm release of OpenEverest v1's chart, openeverest 1.x, in everest-system",
			remedy:  "If v1 is installed in another namespace, pass it with --namespace. everestctl installs v1 in everest-system.",
		},
		{
			name: "two",
			releases: []*release.Release{
				v1test.NewHelmRelease("everest", 1, release.StatusDeployed, "1.17.1"),
				v1test.NewHelmRelease("everest-system", 1, release.StatusDeployed, "1.18.0"),
			},
			message: "everest-system has 2 Helm releases of OpenEverest v1's chart, everest, everest-system, so the tool can't tell which is v1.",
			remedy:  "Pass the name of the release of v1 with --release.",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := installation(t).without("Secret").withReleases(t, tc.releases...)
			inv, err := inventory.Discover(t.Context(), v1test.NewClient(t, nil, objs...), v1test.SystemNamespace, "")
			require.NoError(t, err)
			a := Assess(&Input{Inventory: inv})
			require.NotEmpty(t, a.Findings)
			f := a.Findings[0]
			assert.Equal(t, NoRelease, f.Code)
			assert.Contains(t, f.Message, tc.message)
			assert.Equal(t, tc.remedy, f.Remedy)
		})
	}
}
