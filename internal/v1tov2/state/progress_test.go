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

package state

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/version"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

const ns = "everest-system"

func TestProgressUpdate(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().Build()
	s := NewStore(c, ns)
	_, err := s.Load(t.Context())
	require.ErrorIs(t, err, ErrNoProgress)

	p, err := s.Update(t.Context(), func(p *Progress) error {
		p.MigrationID = "m1"
		p.State = StatePrepared
		p.Phase(PhasePrepare).State = StepDone
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, ProgressSchemaVersion, p.SchemaVersion)

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: ProgressName}, cm))
	assert.Equal(t, ManagedBy, cm.Labels[ManagedByLabel])
	assert.Contains(t, cm.Data[ProgressKey], `"migrationId":"m1"`)

	got, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "m1", got.MigrationID)
	assert.True(t, got.PhaseDone(PhasePrepare))
	assert.False(t, got.PhaseDone(PhaseSwitch))

	_, err = s.Update(t.Context(), func(*Progress) error { return errors.New("no") })
	require.EqualError(t, err, "write the progress record: no")
}

func TestProgressUpdateRetriesOnConflict(t *testing.T) {
	t.Parallel()

	conflicts := 2
	base := fake.NewClientBuilder().Build()
	s := NewStore(base, ns)
	_, err := s.Update(t.Context(), func(p *Progress) error { p.MigrationID = "m1"; return nil })
	require.NoError(t, err)

	c := interceptor.NewClient(base, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if conflicts > 0 {
				conflicts--
				// Another run writes in between.
				other := NewStore(c, ns)
				if _, err := other.Update(ctx, func(p *Progress) error {
					p.Record(Event{Phase: "other", Result: "done"})
					return nil
				}); err != nil {
					return err
				}
				return apierrors.NewConflict(corev1.Resource("configmaps"), ProgressName, errors.New("conflict"))
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	calls := 0
	p, err := NewStore(c, ns).Update(t.Context(), func(p *Progress) error {
		calls++
		p.Record(Event{Phase: "switch", Result: "started"})
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, calls, "mutate is applied again on every conflict")
	// The other writes are kept: mutate was applied to a fresh read.
	assert.Len(t, p.History, 3)
	assert.Equal(t, "switch", p.History[2].Phase)
}

func TestProgressSchemaVersion(t *testing.T) {
	t.Parallel()

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: ProgressName},
		Data:       map[string]string{ProgressKey: `{"schemaVersion":99}`},
	}
	s := NewStore(fake.NewClientBuilder().WithObjects(cm).Build(), ns)
	_, err := s.Load(t.Context())
	require.ErrorIs(t, err, report.ErrPrecondition)
	_, err = s.Update(t.Context(), func(*Progress) error { return nil })
	require.ErrorIs(t, err, report.ErrPrecondition)
}

func TestProgressHelpers(t *testing.T) {
	t.Parallel()

	p := &Progress{}
	for range historyLimit + 5 {
		p.Record(Event{Phase: "switch"})
	}
	assert.Len(t, p.History, historyLimit)

	ph := p.Phase("switch")
	assert.Same(t, ph, p.Phase("switch"))
	s := ph.Step("snapshot")
	s.State = StepDone
	assert.Equal(t, StepDone, ph.Step("snapshot").State)
	assert.Len(t, ph.Steps, 1)

	p.Databases = []DatabaseProgress{{Namespace: "db", Name: "a"}}
	require.NotNil(t, p.Database("db", "a"))
	assert.Nil(t, p.Database("db", "b"))
}

func TestCheckCluster(t *testing.T) {
	t.Parallel()

	p := &Progress{Cluster: report.Cluster{UID: "u1", Namespace: ns}}
	require.NoError(t, p.CheckCluster(report.Cluster{UID: "u1", Namespace: ns, Context: "other"}))
	require.ErrorIs(t, p.CheckCluster(report.Cluster{UID: "u2", Namespace: ns}), report.ErrPrecondition)
	require.ErrorIs(t, p.CheckCluster(report.Cluster{UID: "u1", Namespace: "x"}), report.ErrPrecondition)
	p.Cluster.Release = "everest"
	require.NoError(t, p.CheckCluster(report.Cluster{UID: "u1", Namespace: ns}), "a release found or not")
	require.NoError(t, p.CheckCluster(report.Cluster{UID: "u1", Namespace: ns, Release: "everest"}))
	require.ErrorIs(t, p.CheckCluster(report.Cluster{UID: "u1", Namespace: ns, Release: "other"}), report.ErrPrecondition)
}

func TestCheckTool(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		started, current string
		wantErr          bool
		wantWarning      bool
	}{
		{started: "2.0.0", current: "2.0.0"},
		{started: "2.0.0", current: "2.0.1", wantWarning: true},
		{started: "2.0.0", current: "2.1.0", wantErr: true},
		{started: "2.0.0", current: "3.0.0", wantErr: true},
		{started: "2.0.0", current: "0.0.0-dev", wantWarning: true},
		{started: "", current: "2.0.0"},
	}
	for _, tc := range testCases {
		t.Run(tc.started+"->"+tc.current, func(t *testing.T) {
			t.Parallel()
			p := &Progress{Tool: version.Info{Version: tc.started}}
			warning, err := p.CheckTool(version.Info{ProjectName: "openeverest-v1-to-v2", Version: tc.current})
			if tc.wantErr {
				require.ErrorIs(t, err, report.ErrPrecondition)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantWarning, warning != "", warning)
		})
	}
}

func TestCheckOrder(t *testing.T) {
	t.Parallel()

	done := func(phases ...string) *Progress {
		p := &Progress{}
		for _, ph := range phases {
			p.Phase(ph).State = StepDone
		}
		return p
	}
	adopting := done(PhasePrepare, PhaseSwitch)
	adopting.Databases = []DatabaseProgress{{Namespace: "db", Name: "a", State: DBv1}, {Namespace: "db", Name: "b", State: DBv1}}
	adopting.Phase(AdoptScope("db", "b")).Step(CreateInstanceStep).State = StepRunning
	unadopted := done(PhasePrepare, PhaseSwitch)
	unadopted.Databases = []DatabaseProgress{{Namespace: "db", Name: "a", State: DBv1}, {Namespace: "db", Name: "b", State: DBv1}}
	markedAdopting := done(PhasePrepare, PhaseSwitch)
	markedAdopting.Databases = []DatabaseProgress{{Namespace: "db", Name: "a", State: DBv1}, {Namespace: "db", Name: "b", State: DBAdopting}}
	verificationFailed := done(PhasePrepare, PhaseSwitch)
	verificationFailed.Databases = []DatabaseProgress{{Namespace: "db", Name: "a", State: DBv1}, {Namespace: "db", Name: "b", State: DBVerificationFailed}}
	allAdopted := done(PhasePrepare, PhaseSwitch)
	allAdopted.Databases = []DatabaseProgress{{Namespace: "db", Name: "a", State: DBAdopted}, {Namespace: "db", Name: "b", State: DBDropped}}
	switchFailed := done(PhasePrepare)
	switchFailed.Phase(PhaseSwitch).State = StepFailed
	rolledBack := done(PhasePrepare, PhaseSwitch, PhaseRollback)
	rolledBack.State = StateRolledBack
	finalized := done(PhasePrepare, PhaseSwitch, PhaseFinalize)
	finalized.State = StateDone
	rollingBack := done(PhasePrepare, PhaseSwitch)
	rollingBack.Phase(PhaseRollback).State = StepFailed
	rollingBack.State = StateRollingBack
	// An adoption the database list no longer names.
	unlisted := done(PhasePrepare, PhaseSwitch)
	unlisted.Phase(AdoptScope("db", "gone")).Step(CreateInstanceStep).State = StepDone

	testCases := []struct {
		name          string
		p             *Progress
		phase         string
		dropUnadopted bool
		wantErr       string
	}{
		{name: "prepare first", phase: PhasePrepare},
		{name: "prepare again", p: done(PhasePrepare), phase: PhasePrepare},
		{name: "prepare after switch", p: switchFailed, phase: PhasePrepare, wantErr: "switch has started"},
		{name: "prepare after rollback", p: rolledBack, phase: PhasePrepare},
		{name: "switch before prepare", phase: PhaseSwitch, wantErr: "switch needs prepare done first"},
		{name: "switch", p: done(PhasePrepare), phase: PhaseSwitch},
		{name: "switch after rollback", p: rolledBack, phase: PhaseSwitch, wantErr: "rolled back"},
		{name: "adopt before switch", p: switchFailed, phase: PhaseAdopt, wantErr: "adopt needs switch done first"},
		{name: "adopt", p: done(PhasePrepare, PhaseSwitch), phase: PhaseAdopt},
		{name: "finalize unadopted", p: unadopted, phase: PhaseFinalize, wantErr: "not adopted: db/a, db/b"},
		{name: "finalize drop unadopted", p: unadopted, phase: PhaseFinalize, dropUnadopted: true},
		{name: "finalize adopting", p: adopting, phase: PhaseFinalize, wantErr: "done and verified: db/b (adopting)"},
		{name: "finalize drop unadopted adopting", p: adopting, phase: PhaseFinalize, dropUnadopted: true, wantErr: "done and verified: db/b (adopting)"},
		{name: "finalize drop unadopted marked adopting", p: markedAdopting, phase: PhaseFinalize, dropUnadopted: true, wantErr: "db/b (adopting)"},
		{name: "finalize drop unadopted verification failed", p: verificationFailed, phase: PhaseFinalize, dropUnadopted: true, wantErr: "db/b (verification-failed)"},
		{name: "finalize verification failed", p: verificationFailed, phase: PhaseFinalize, wantErr: "db/b (verification-failed)"},
		{name: "finalize", p: allAdopted, phase: PhaseFinalize},
		{name: "rollback nothing", phase: PhaseRollback, wantErr: "nothing to roll back"},
		{name: "rollback before switch", p: done(PhasePrepare), phase: PhaseRollback, wantErr: "switch hasn't started"},
		{name: "rollback failed switch", p: switchFailed, phase: PhaseRollback},
		{name: "rollback past create-instance", p: adopting, phase: PhaseRollback, wantErr: "adoption started for db/b (at step create-instance). Adopt creates"},
		{name: "rollback adopted", p: allAdopted, phase: PhaseRollback, wantErr: "adoption started for db/a"},
		{name: "rollback after finalize", p: finalized, phase: PhaseRollback, wantErr: "finalize has removed v1"},
		{name: "rollback past create-instance unlisted", p: unlisted, phase: PhaseRollback, wantErr: "adoption started for db/gone"},
		{name: "rollback resumes", p: rollingBack, phase: PhaseRollback},
		{name: "prepare while rolling back", p: rollingBack, phase: PhasePrepare, wantErr: "a rollback to v1 is under way"},
		{name: "switch while rolling back", p: rollingBack, phase: PhaseSwitch, wantErr: "a rollback to v1 is under way"},
		{name: "adopt while rolling back", p: rollingBack, phase: PhaseAdopt, wantErr: "a rollback to v1 is under way"},
		{name: "finalize while rolling back", p: rollingBack, phase: PhaseFinalize, dropUnadopted: true, wantErr: "a rollback to v1 is under way"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckOrder(tc.p, tc.phase, tc.dropUnadopted)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, report.ErrPrecondition)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestProgressBounded(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("é", MaxTextLen)
	p := &Progress{}
	p.Phase(PhaseSwitch).Step("install-core").Error = long
	p.Phase(PhaseSwitch).Failure = &report.Failure{What: long, Databases: long, Next: long}
	p.Databases = []DatabaseProgress{{Error: long}}
	p.Record(Event{Result: long})
	p.bound()
	for _, got := range []string{
		p.Phases[PhaseSwitch].Steps[0].Error, p.Phases[PhaseSwitch].Failure.What, p.Phases[PhaseSwitch].Failure.Databases,
		p.Phases[PhaseSwitch].Failure.Next, p.Databases[0].Error, p.History[0].Result,
	} {
		assert.LessOrEqual(t, len(got), MaxTextLen)
		assert.True(t, utf8.ValidString(got))
		assert.True(t, strings.HasSuffix(got, " [...]"))
	}
	assert.Equal(t, "short", Truncate("short", 10))
}
