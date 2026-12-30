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
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func readRecordFixture(t *testing.T) *corev1.Secret {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v1-db-namespace-record.json"))
	require.NoError(t, err)
	s := &corev1.Secret{}
	require.NoError(t, json.Unmarshal(b, s))
	return s
}

func TestReleaseFromRealV1Record(t *testing.T) {
	t.Parallel()

	s := readRecordFixture(t)
	rel, err := ReleaseFromRecord(s)
	require.NoError(t, err)
	assert.Equal(t, "everest", rel.Name)
	assert.Equal(t, "everest", rel.Namespace)
	assert.Equal(t, 1, rel.Version)
	assert.Equal(t, release.StatusDeployed, rel.Info.Status)
	assert.Equal(t, DBNamespaceChart, rel.Chart.Metadata.Name)
	assert.Equal(t, "1.17.1", rel.Chart.Metadata.Version)
	assert.Equal(t, true, rel.Config["pxc"])
	assert.NotEmpty(t, rel.Chart.Templates, "the record keeps the templates of the chart itself, though not its subcharts: rollback needs the chart archive for those")
	assert.NotEmpty(t, rel.Hooks)

	objs, err := DecodeManifest(rel.Manifest)
	require.NoError(t, err)
	kinds := make(map[string]int)
	for _, o := range objs {
		kinds[o.GetKind()]++
	}
	assert.Equal(t, 3, kinds["Subscription"])

	r, err := recordOf(s)
	require.NoError(t, err)
	assert.True(t, r.IsV1())
	assert.Equal(t, 1, r.Major())
	assert.Equal(t, types.UID("aaeefdc2-20ed-4910-8166-626fe44446ac"), r.Secret.UID)

	// EncodeRecord writes what ReleaseFromRecord reads.
	data, err := EncodeRecord(rel)
	require.NoError(t, err)
	again, err := ReleaseFromRecord(&corev1.Secret{Data: map[string][]byte{releaseKey: data}})
	require.NoError(t, err)
	assert.Equal(t, rel.Manifest, again.Manifest)
}

// recordSecret returns the record Secret of a revision.
func recordSecret(t *testing.T, namespace, name string, revision int, status release.Status, chartName, version string) *corev1.Secret {
	t.Helper()
	rel := &release.Release{
		Name: name, Namespace: namespace, Version: revision,
		Info:  &release.Info{Status: status},
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: chartName, Version: version, AppVersion: version}},
	}
	data, err := EncodeRecord(rel)
	require.NoError(t, err)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      RecordName(name, revision),
			UID:       types.UID(namespace + "-" + name + "-v" + strconv.Itoa(revision)),
			Labels:    map[string]string{ownerLabel: owner, nameLabel: name, revisionLabel: strconv.Itoa(revision), statusLabel: status.String()},
		},
		Type: "helm.sh/release.v1",
		Data: map[string][]byte{releaseKey: data},
	}
}

func TestDiscoverV1Releases(t *testing.T) {
	t.Parallel()

	const sys = "everest-system"
	testCases := []struct {
		name     string
		objs     func(t *testing.T) []client.Object
		release  string
		dbNS     []string
		wantMain string
		wantDB   []string
		wantErr  string
	}{
		{
			name: "everestctl",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{
					recordSecret(t, sys, sys, 1, release.StatusSuperseded, CoreChart, "1.17.1"),
					recordSecret(t, sys, sys, 2, release.StatusDeployed, CoreChart, "1.18.0"),
					recordSecret(t, "db-a", "db-a", 1, release.StatusDeployed, DBNamespaceChart, "1.18.0"),
					recordSecret(t, "db-b", "db-b", 1, release.StatusDeployed, DBNamespaceChart, "1.18.0"),
					recordSecret(t, "db-b", "unrelated", 1, release.StatusDeployed, "redis", "1.0.0"),
				}
			},
			dbNS:     []string{"db-a", "db-b", "db-c"},
			wantMain: sys + "@2",
			wantDB:   []string{"db-a", "db-b"},
		},
		{
			name: "helm install",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{recordSecret(t, sys, "everest", 1, release.StatusDeployed, CoreChart, "1.17.1")}
			},
			dbNS:     []string{"everest"},
			wantMain: "everest@1",
		},
		{
			name: "a v2 release of the same name is not v1",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{
					recordSecret(t, sys, sys, 1, release.StatusDeployed, CoreChart, "2.0.0"),
					recordSecret(t, sys, "everest", 1, release.StatusDeployed, CoreChart, "1.17.1"),
				}
			},
			wantMain: "everest@1",
		},
		{
			name:    "none",
			objs:    func(*testing.T) []client.Object { return nil },
			wantErr: "no OpenEverest v1 Helm release found in everest-system",
		},
		{
			name: "two",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{
					recordSecret(t, sys, sys, 1, release.StatusDeployed, CoreChart, "1.17.1"),
					recordSecret(t, sys, "everest", 1, release.StatusDeployed, CoreChart, "1.17.1"),
				}
			},
			wantErr: "everest-system has 2 releases of chart openeverest 1.x (everest, everest-system): pass --release",
		},
		{
			name: "--release picks one of two",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{
					recordSecret(t, sys, sys, 1, release.StatusDeployed, CoreChart, "1.17.1"),
					recordSecret(t, sys, "everest", 1, release.StatusDeployed, CoreChart, "1.17.1"),
				}
			},
			release:  "everest",
			wantMain: "everest@1",
		},
		{
			name: "--release names a v2 release",
			objs: func(t *testing.T) []client.Object {
				t.Helper()
				return []client.Object{recordSecret(t, sys, sys, 1, release.StatusDeployed, CoreChart, "2.0.0")}
			},
			release: sys,
			wantErr: "the release everest-system in everest-system is of chart openeverest with appVersion \"2.0.0\", not openeverest 1.x",
		},
		{
			name:    "--release names no release",
			objs:    func(*testing.T) []client.Object { return nil },
			release: "everest",
			wantErr: "no release everest in everest-system",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithObjects(tc.objs(t)...).Build()
			got, err := DiscoverV1Releases(t.Context(), c, sys, tc.release, tc.dbNS)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantMain, got.Main.Name+"@"+strconv.Itoa(got.Main.Revision))
			assert.True(t, got.Main.IsV1())
			var db []string
			for _, r := range got.DBNamespaces {
				db = append(db, r.Name)
				assert.Equal(t, r.Name, r.Namespace)
			}
			assert.Equal(t, tc.wantDB, db)
			assert.Len(t, got.All(), 1+len(tc.wantDB))
		})
	}
}

func TestRecordIsV1(t *testing.T) {
	t.Parallel()

	assert.True(t, Record{Chart: CoreChart, Version: "1.18.0", AppVersion: "1.18.0"}.IsV1())
	assert.True(t, Record{Chart: DBNamespaceChart, Version: "1.18.0", AppVersion: "1.18.0"}.IsV1())
	assert.False(t, Record{Chart: CoreChart, Version: "2.0.0-alpha.2", AppVersion: "2.0.0-alpha.2"}.IsV1())
	assert.False(t, Record{Chart: CoreChart, Version: "garbage", AppVersion: "garbage"}.IsV1())
	assert.False(t, Record{Chart: "provider-percona-xtradb-cluster", Version: "1.0.0", AppVersion: "1.0.0"}.IsV1())

	// The release a chart carries is its appVersion, whatever its version.
	assert.True(t, Record{Chart: CoreChart, Version: "2.0.0", AppVersion: "1.18.0"}.IsV1Main())
	assert.False(t, Record{Chart: CoreChart, Version: "1.18.0", AppVersion: "2.0.0"}.IsV1Main())
	assert.Equal(t, 2, Record{Chart: CoreChart, Version: "1.18.0", AppVersion: "2.0.0"}.Major())
	// With no appVersion, nothing takes the release for v2's.
	assert.True(t, Record{Chart: CoreChart, Version: "2.0.0"}.IsV1Main())
	assert.Equal(t, -1, Record{Chart: CoreChart, Version: "2.0.0"}.Major())
}

func TestDiscoverV1ReleasesRefusesNoAppVersion(t *testing.T) {
	t.Parallel()
	_, err := mainRelease([]Record{{Name: "everest", Namespace: "everest-system", Revision: 3, Chart: CoreChart, Version: "1.18.0"}}, "everest-system", "")
	require.ErrorContains(t, err, "the Helm release everest-system/everest, revision 3, is of chart openeverest 1.18.0, which has no appVersion")
}
