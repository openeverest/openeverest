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

package prepare

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestBackupName(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 10, 4, 5, 0, time.FixedZone("CET", 3600))
	assert.Equal(t, "mig-pxc-pre-v2-20261221090405", BackupName("mig-pxc", now))
	long := BackupName(strings.Repeat("a", 60), now)
	assert.LessOrEqual(t, len(long), 63)
	assert.False(t, strings.HasSuffix(long, "-"))
}

func TestCheckBackups(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	c := v1test.NewClient(t, nil, v1test.Installation(t)...)
	inv, err := inventory.Discover(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)

	checks, err := CheckBackups(t.Context(), c, inv, nil, 24*time.Hour, now)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	by := make(map[string]BackupCheck)
	for _, chk := range checks {
		by[chk.Name] = chk
	}
	pxc := by["mig-pxc"]
	assert.Equal(t, "mig-pxc-backup", pxc.Latest, "the fixtures' succeeded backup")
	assert.False(t, pxc.Recent, "taken weeks before now")
	assert.Equal(t, "mig-s3", pxc.Storage)
	assert.Empty(t, by["mig-pg"].Latest)
	assert.Equal(t, "mig-s3", by["mig-pg"].Storage, "the namespace's only storage")

	checks, err = CheckBackups(t.Context(), c, inv, nil, 365*24*time.Hour, now)
	require.NoError(t, err)
	for _, chk := range checks {
		if chk.Name == "mig-pxc" {
			assert.True(t, chk.Recent)
		}
	}
}

func TestCheckBackupsImportable(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	c := v1test.NewClient(t, nil, v1test.Installation(t)...)
	inv, err := inventory.Discover(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)
	plan := &planfile.Plan{}
	for _, db := range inv.Databases {
		dp := planfile.DatabasePlan{Namespace: db.Namespace, Name: db.Name}
		if db.Name == "mig-pg" {
			dp.Backup = &planfile.BackupPlan{Converts: []string{"mig-s3"}}
		}
		plan.Databases = append(plan.Databases, dp)
	}

	checks, err := CheckBackups(t.Context(), c, inv, plan, 24*time.Hour, now)
	require.NoError(t, err)
	for _, chk := range checks {
		if chk.Name == "mig-pg" {
			assert.Equal(t, "mig-s3", chk.Storage, "a storage whose backups adopt converts")
			continue
		}
		assert.Empty(t, chk.Storage, "%s: adopt wouldn't convert a backup to mig-s3", chk.Key())
		assert.Equal(t, "its storage mig-s3 isn't one whose backups adopt converts to v2", chk.NoStorage)
	}
}

func TestStorageOf(t *testing.T) {
	t.Parallel()
	db := &inventory.Database{}
	s, why := storageOf(db, nil, []string{"a", "b"}, nil)
	assert.Empty(t, s)
	assert.Equal(t, "its namespace has 2 BackupStorages and it uses none of them", why)
	s, _ = storageOf(db, &v1Backup{storage: "b"}, []string{"a"}, nil)
	assert.Equal(t, "b", s, "its latest backup's storage before the namespace's only one")
	db.Backup.PITR = inventory.PITR{Enabled: true, BackupStorageName: "c"}
	s, _ = storageOf(db, &v1Backup{storage: "b"}, []string{"a"}, []string{"a", "b"})
	assert.Equal(t, "b", s, "c isn't imported")
	_, why = storageOf(&inventory.Database{}, nil, nil, nil)
	assert.Equal(t, "its namespace has no BackupStorage", why)
}

func TestDiffActions(t *testing.T) {
	t.Parallel()
	a := planfile.Action{Phase: "switch", Step: "freeze-v1", Verb: planfile.VerbDelete, Object: kube.ObjRef{Kind: "X", Name: "a"}}
	b := planfile.Action{Phase: "switch", Step: "freeze-v1", Verb: planfile.VerbDelete, Object: kube.ObjRef{Kind: "X", Name: "b"}}
	assert.Empty(t, DiffActions([]planfile.Action{a, b}, []planfile.Action{b, a}))
	diff := DiffActions([]planfile.Action{a}, []planfile.Action{b})
	require.Len(t, diff, 2)
	assert.True(t, strings.HasPrefix(diff[0], "- "))
	assert.True(t, strings.HasPrefix(diff[1], "+ "))
}
