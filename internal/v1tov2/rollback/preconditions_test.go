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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// TestSwitchStarted: a re-run of a done switch moves the start of its
// phase, not the start rollback goes by.
func TestSwitchStarted(t *testing.T) {
	t.Parallel()

	first := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	rerun := metav1.NewTime(first.Add(time.Hour))
	p := &state.Progress{Phases: map[string]*state.PhaseProgress{state.PhaseSwitch: {StartedAt: &rerun}}}
	l := &state.Ledger{SwitchSnapshot: &state.PodSnapshot{At: metav1.NewTime(first)}}
	assert.Equal(t, first, SwitchStarted(p, l))
	assert.Equal(t, rerun.Time, SwitchStarted(p, &state.Ledger{}), "switch stopped before its snapshot")
	assert.True(t, SwitchStarted(&state.Progress{}, nil).IsZero())
}

func TestCheckNoUserV2Objects(t *testing.T) {
	t.Parallel()

	ours := obj("backup.openeverest.io/v1alpha1", "BackupStorage", "db", "s3", "bs-1")
	ours.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy})
	f := newFixture(t, nil, ours)
	require.NoError(t, CheckNoUserV2Objects(t.Context(), f.c), "the migration's own storage")

	instance := obj("core.openeverest.io/v1alpha1", "Instance", "db", "new-db", "i-1")
	destination := obj("monitoring.openeverest.io/v1alpha1", "MonitoringDestination", "db", "pmm", "md-1")
	f = newFixture(t, nil, ours, instance, destination)
	err := CheckNoUserV2Objects(t.Context(), f.c)
	require.ErrorIs(t, err, report.ErrPrecondition)
	assert.Contains(t, err.Error(), "Instance db/new-db")
	assert.Contains(t, err.Error(), "MonitoringDestination db/pmm")
	assert.NotContains(t, err.Error(), "s3")
	assert.Empty(t, f.writes.n)
}
