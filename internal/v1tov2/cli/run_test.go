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

package cli

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// fakeChain records what the phases run chains did.
type fakeChain struct {
	ran []string
	// yes is whether each phase ran confirmed.
	yes map[string]bool
	// all and timeout are the flags adopt got; finalizeTimeout is the
	// one finalize got.
	all             bool
	timeout         time.Duration
	finalizeTimeout time.Duration
	fail            string
}

// phases returns phases that record what they do, and mark prepare and
// switch done.
func (f *fakeChain) phases() []phase {
	out := make([]phase, 0, len(runOrder))
	for _, name := range runOrder {
		p := phase{name: name, mutating: true}
		p.run = func(ctx context.Context, env *Env) (any, error) {
			f.ran = append(f.ran, name)
			f.yes[name] = env.Options.Yes
			if name == f.fail {
				return nil, errors.New("boom")
			}
			if name == state.PhasePrepare || name == state.PhaseSwitch {
				_, err := env.Progress.Update(ctx, func(p *state.Progress) error {
					p.Cluster = env.Cluster
					p.Tool = toolVersion()
					p.Phase(name).State = state.StepDone
					return nil
				})
				return struct{}{}, err
			}
			return struct{}{}, nil
		}
		switch name {
		case state.PhaseAdopt:
			p.flags = func(fs *pflag.FlagSet) {
				fs.BoolVar(&f.all, "all", false, "")
				fs.DurationVar(&f.timeout, "backup-timeout", time.Hour, "")
			}
		case state.PhaseFinalize:
			p.flags = func(fs *pflag.FlagSet) {
				fs.DurationVar(&f.finalizeTimeout, "backup-timeout", time.Hour, "")
			}
		}
		out = append(out, p)
	}
	return out
}

func runApp(c client.Client, terminal bool, f *fakeChain) *app {
	a := mutatingApp(c, terminal, nil)
	a.phases = []phase{runPhaseOf(f.phases())}
	return a
}

func TestRun(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		args     []string
		terminal bool
		stdin    string
		progress func(p *state.Progress)
		fail     string
		ran      []string
		err      string
		exit     int
	}{
		{
			name: "stops before finalize",
			args: []string{"--yes"},
			ran:  []string{"assess", "plan", "prepare", "switch", "adopt"},
		},
		{
			name: "--finalize",
			args: []string{"--yes", "--finalize"},
			ran:  []string{"assess", "plan", "prepare", "switch", "adopt", "finalize"},
		},
		{
			name: "--until plan needs no confirmation",
			args: []string{"--until", "plan"},
			ran:  []string{"assess", "plan"},
		},
		{
			name: "no terminal and no --yes",
			err:  "run asks to confirm switch, the first adoption and finalize, and there is no terminal to confirm them on",
			exit: ExitBlocked,
		},
		{
			name: "no terminal, until switch",
			args: []string{"--until", "switch"},
			err:  "no terminal",
			exit: ExitBlocked,
		},
		{
			name:     "gate 1 confirmed on the terminal",
			terminal: true,
			stdin:    "k3d-everest\n",
			args:     []string{"--until", "switch"},
			ran:      []string{"assess", "plan", "prepare", "switch"},
		},
		{
			name:     "gate 1 refused on the terminal",
			terminal: true,
			stdin:    "nope\n",
			ran:      []string{"assess", "plan", "prepare"},
			err:      `not confirmed: typed "nope"`,
			exit:     ExitBlocked,
		},
		{
			name: "resumes after prepare: no new plan",
			args: []string{"--yes"},
			progress: func(p *state.Progress) {
				p.Phase(state.PhasePrepare).State = state.StepDone
			},
			ran: []string{"switch", "adopt"},
		},
		{
			name: "resumes after switch",
			args: []string{"--yes", "--finalize"},
			progress: func(p *state.Progress) {
				p.Phase(state.PhasePrepare).State = state.StepDone
				p.Phase(state.PhaseSwitch).State = state.StepDone
			},
			ran: []string{"adopt", "finalize"},
		},
		{
			name: "stops at the first failure",
			args: []string{"--yes", "--finalize"},
			fail: "switch",
			ran:  []string{"assess", "plan", "prepare", "switch"},
			err:  "boom",
			exit: ExitFailed,
		},
		{
			name: "not a phase",
			args: []string{"--yes", "--until", "nope"},
			err:  "--until nope: not a phase",
			exit: ExitBlocked,
		},
		{
			name: "--until and --finalize",
			args: []string{"--yes", "--until", "adopt", "--finalize"},
			err:  "contradict",
			exit: ExitBlocked,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
			if tc.progress != nil {
				_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
					p.Cluster = testCluster()
					p.Tool = toolVersion()
					tc.progress(p)
					return nil
				})
				require.NoError(t, err)
			}
			f := &fakeChain{yes: make(map[string]bool), fail: tc.fail}
			workdir := t.TempDir()
			args := append([]string{"run", "--workdir", workdir}, tc.args...)
			stdout, _, err := executeIn(t, runApp(c, tc.terminal, f), tc.stdin, args...)
			assert.Equal(t, tc.ran, f.ran)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				assert.Equal(t, tc.exit, ExitStatus(err))
				return
			}
			require.NoError(t, err)
			for _, name := range tc.ran {
				assert.FileExists(t, filepath.Join(workdir, name+".json"), "each phase writes its report")
			}
			assert.FileExists(t, filepath.Join(workdir, "run.json"))
			if slices.Contains(tc.ran, state.PhaseSwitch) {
				assert.True(t, f.yes[state.PhaseSwitch], "switch runs confirmed by gate 1")
			}
			if slices.Contains(tc.ran, state.PhaseAdopt) {
				assert.True(t, f.all, "run adopts every database")
			}
			if slices.Contains(tc.ran, state.PhaseAdopt) && !slices.Contains(tc.ran, state.PhaseFinalize) {
				assert.Contains(t, stdout, "Next: openeverest-v1-to-v2 finalize")
			}
		})
	}
}

func TestRunAsksAgainAtTheFirstAdoptionAndFinalize(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	f := &fakeChain{yes: make(map[string]bool)}
	args := []string{"run", "--workdir", t.TempDir(), "--finalize"}
	_, _, err := executeIn(t, runApp(c, true, f), "k3d-everest\n", args...)
	require.NoError(t, err)
	assert.Equal(t, []string{"assess", "plan", "prepare", "switch", "adopt", "finalize"}, f.ran)
	assert.True(t, f.yes[state.PhaseSwitch], "gate 1 confirms switch")
	assert.False(t, f.yes[state.PhaseAdopt], "adopt asks again: gate 2")
	assert.False(t, f.yes[state.PhaseFinalize], "finalize asks again")
}

func TestRunUntilPlanTakesNoLock(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		until string
		err   error
	}{
		{until: "assess"},
		{until: "plan"},
		{until: "prepare", err: state.ErrLocked},
	} {
		t.Run(tc.until, func(t *testing.T) {
			t.Parallel()
			// Another run holds the lock.
			c := v1test.NewClient(t, nil, v1test.NewKubeSystem(), liveLease())
			f := &fakeChain{yes: make(map[string]bool)}
			args := []string{"run", "--workdir", t.TempDir(), "--yes", "--until", tc.until}
			_, _, err := executeIn(t, runApp(c, false, f), "", args...)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Empty(t, f.ran)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.until, f.ran[len(f.ran)-1])
		})
	}
}

func TestRunPassesFlagsOn(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	f := &fakeChain{yes: make(map[string]bool)}
	_, _, err := executeIn(t, runApp(c, false, f), "", "run", "--workdir", t.TempDir(), "--yes", "--finalize", "--backup-timeout", "5m")
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, f.timeout, "adopt's flag")
	assert.Equal(t, 5*time.Minute, f.finalizeTimeout, "finalize's flag of the same name")

	out, err := execute(t, runApp(c, false, &fakeChain{yes: make(map[string]bool)}), "run", "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "--backup-timeout")
	assert.Contains(t, out, "--until")
	assert.NotContains(t, out, "--all[", "run adopts every database")
}

func TestStopPhase(t *testing.T) {
	t.Parallel()

	got, err := stopPhase(&runOptions{until: "finalize", finalize: true})
	require.NoError(t, err)
	assert.Equal(t, "finalize", got)
	_, err = stopPhase(&runOptions{until: "x"})
	require.ErrorIs(t, err, report.ErrPrecondition)
}
