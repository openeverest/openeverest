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
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

//nolint:gochecknoglobals // a test flag
var update = flag.Bool("update", false, "update the golden files in testdata")

// golden compares got with the golden file name in testdata, or with
// -update writes got to it.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}
	want, err := os.ReadFile(path) //nolint:gosec // the test's own file.
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

// blockedInstallation is the installation of the fixtures with something
// to find about the installation, an engine and each database.
func blockedInstallation(t *testing.T) objects {
	t.Helper()
	dataImport := withState(t, copyOf(t, "dij-pg.yaml", "everest", "mig-pg-import-2"), "Running")
	require.NoError(t, unstructured.SetNestedField(dataImport.Object, "mig-pg", "spec", "targetClusterName"))
	return installation(t).
		set(t, "DatabaseCluster", "mig-psmdb", true, "spec", "paused").
		set(t, "DatabaseCluster", "mig-psmdb", "paused", "status", "status").
		set(t, "DatabaseCluster", "mig-pxc", []any{schedule("daily", "mig-azure")}, "spec", "backup", "schedules").
		set(t, "DatabaseCluster", "mig-pxc", "mig-pmm", "spec", "monitoring", "monitoringConfigName").
		set(t, "MonitoringConfig", "mig-pmm", "", "status", "pmmServerVersion").
		set(t, "DatabaseClusterBackup", "mig-pxc-backup", "mig-azure", "spec", "backupStorageName").
		with(azureStorage(t, "mig-azure"), azureStorage(t, "old-azure"), dataImport).
		with(pxcIn(t, "a-team", "1.19.0")...).
		with(v1test.NewNamespace("b-team", nil), copyOf(t, "dc-pxc.yaml", "b-team", "orders"))
}

func TestWriteTable(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		// selection chooses the provider releases; nil chooses none.
		selection *selection
		golden    string
	}{
		{
			name:      "nothing blocks",
			objects:   providerReady,
			selection: &selection{},
			golden:    "ready.txt",
		},
		{
			name:      "blocked",
			objects:   blockedInstallation,
			selection: &selection{},
			golden:    "blocked.txt",
		},
		{
			name:      "today, before the providers are stamped",
			objects:   installation,
			selection: &selection{today: true},
			golden:    "today.txt",
		},
		{
			name: "no release and no databases",
			objects: func(t *testing.T) objects {
				t.Helper()
				return installation(t).without("Secret").without("DatabaseCluster")
			},
			golden: "empty.txt",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := assessObjects(t, tc.objects(t))
			if tc.selection != nil {
				a = assessWithProviders(t, tc.objects(t), *tc.selection)
			}
			var out bytes.Buffer
			require.NoError(t, a.WriteTable(&out))
			golden(t, tc.golden, out.Bytes())
		})
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()

	a := assessWithProviders(t, blockedInstallation(t), selection{})
	got, err := json.MarshalIndent(a, "", "  ")
	require.NoError(t, err)
	golden(t, "blocked.json", append(got, '\n'))

	var decoded Assessment
	require.NoError(t, json.Unmarshal(got, &decoded))
	assert.True(t, decoded.Blocked)
	assert.Equal(t, a.Findings, decoded.Findings)
	assert.Equal(t, a.Engines, decoded.Engines)
	assert.Equal(t, a.Databases, decoded.Databases)
	assert.Equal(t, a.Providers, decoded.Providers)
}

func TestCounts(t *testing.T) {
	t.Parallel()

	a := &Assessment{
		Findings: []Finding{blocker(V1TooOld, "", "")},
		Engines:  []EngineResult{{Findings: []Finding{warning(OperatorNotFound, "", "")}}},
		Databases: []DatabaseResult{
			{Findings: []Finding{blocker(Paused, "", ""), warning(PMMVersionUnknown, "", "")}},
		},
	}
	assert.Equal(t, 2, a.Count(Blocker))
	assert.Equal(t, 2, a.Count(Warning))
	assert.Equal(t, "2 blockers, 2 warnings", a.Counts())
	assert.Equal(t, "1 blocker, 0 warnings", (&Assessment{Findings: a.Findings}).Counts())
}
