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

	checks, err := CheckBackups(t.Context(), c, inv, 24*time.Hour, now)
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

	checks, err = CheckBackups(t.Context(), c, inv, 365*24*time.Hour, now)
	require.NoError(t, err)
	for _, chk := range checks {
		if chk.Name == "mig-pxc" {
			assert.True(t, chk.Recent)
		}
	}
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
