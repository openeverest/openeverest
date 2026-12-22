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

package framework

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recorder is a testing.TB that records failures instead of failing.
type recorder struct {
	testing.TB

	errors []string
}

func (r *recorder) Helper()                   {}
func (r *recorder) Logf(string, ...any)       {}
func (r *recorder) Errorf(f string, a ...any) { r.errors = append(r.errors, fmt.Sprintf(f, a...)) }

func TestCheckOutages(t *testing.T) {
	t.Parallel()
	d := &Database{Namespace: "everest", Name: "pxc"}
	roll := func(*Database) Budget { return Budget{Outage: time.Minute, Stray: 1, ErrorRate: 0.3} }
	outage := func(dur time.Duration, n int) []Outage { return []Outage{{Duration: dur, Failures: n}} }
	for _, tc := range []struct {
		name   string
		stats  WriterStats
		budget OutageBudget
		fails  int
	}{
		{name: "clean", stats: WriterStats{Writes: 100}, budget: NoOutage},
		{
			name:   "scattered failures, none in a row",
			stats:  WriterStats{Writes: 100, Errors: 40, Rejected: 40, Stray: 40},
			budget: NoOutage, fails: 2,
		},
		{
			name:   "scattered failures, counted only in Errors",
			stats:  WriterStats{Writes: 100, Errors: 40},
			budget: NoOutage, fails: 1,
		},
		{
			name:   "one failed write kubectl couldn't deliver",
			stats:  WriterStats{Writes: 100, Errors: 1, TransportErrors: 3},
			budget: NoOutage, fails: 1,
		},
		{
			name:   "an outage",
			stats:  WriterStats{Writes: 100, Errors: 3, Rejected: 3, Outages: outage(4*time.Second, 3)},
			budget: NoOutage, fails: 2,
		},
		{
			name:   "an outage within budget",
			stats:  WriterStats{Writes: 100, Errors: 20, Rejected: 20, Outages: outage(40*time.Second, 20)},
			budget: roll,
		},
		{
			name:   "an outage over budget",
			stats:  WriterStats{Writes: 100, Errors: 20, Rejected: 20, Outages: outage(2*time.Minute, 20)},
			budget: roll, fails: 1,
		},
		{
			name:   "stray rejections over budget",
			stats:  WriterStats{Writes: 100, Errors: 2, Rejected: 2, Stray: 2},
			budget: roll, fails: 1,
		},
		{
			name:   "error rate over budget",
			stats:  WriterStats{Writes: 60, Errors: 40, Rejected: 40, Outages: outage(50*time.Second, 40)},
			budget: roll, fails: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &recorder{TB: t}
			CheckOutages(r, []*Database{d}, map[string]WriterStats{d.Key(): tc.stats}, tc.budget)
			assert.Len(t, r.errors, tc.fails, "%q", r.errors)
		})
	}

	t.Run("no stats", func(t *testing.T) {
		t.Parallel()
		r := &recorder{TB: t}
		CheckOutages(r, []*Database{d}, nil, NoOutage)
		assert.Len(t, r.errors, 1)
	})
}

func TestFailureRun(t *testing.T) {
	t.Parallel()
	st := &WriterStats{}
	var r failureRun
	now := time.Now()
	r.fail(now, errors.New("first"), true)
	r.fail(now, ErrTransport, false)
	r.end(st)
	assert.Equal(t, 1, st.Stray, "a run too short for an outage leaves its rejected writes stray")
	assert.Empty(t, st.Outages)

	for i := range OutageFailures {
		r.fail(now, fmt.Errorf("mysql -e INSERT ...: exit status 1: ERROR %d", i), true)
	}
	r.end(st)
	assert.Len(t, st.Outages, 1)
	assert.Equal(t, OutageFailures, st.Outages[0].Failures)
	assert.Equal(t, "exit status 1: ERROR 0", st.Outages[0].FirstError, "without the command")
	assert.Equal(t, fmt.Sprintf("exit status 1: ERROR %d", OutageFailures-1), st.Outages[0].LastError)
	assert.Equal(t, 1, st.Stray, "an outage's rejected writes aren't stray")

	r.end(st)
	assert.Len(t, st.Outages, 1, "ending no run adds nothing")
}

func TestNewToken(t *testing.T) {
	t.Parallel()
	a, b := newToken("TestSwitch"), newToken("TestSwitch")
	assert.NotEqual(t, a, b, "two writers of a scenario must not share a token")
	assert.Regexp(t, `^TestSwitch-[0-9a-z]+$`, a)
	assert.LessOrEqual(t, len(newToken(string(make([]byte, 100)))), 64, "the PXC column is VARCHAR(64)")
}

func TestFailureRunSavesPods(t *testing.T) {
	t.Parallel()
	d := &Database{Namespace: "everest", Name: "pxc"}
	var r failureRun
	assert.False(t, r.podsDue(), "no run")
	r.fail(time.Now().Add(-savePodsAfter+time.Minute), errors.New("refused"), true)
	assert.False(t, r.podsDue(), "a short run")

	r.start = time.Now().Add(-savePodsAfter)
	require.True(t, r.podsDue())
	dir := r.podsSaved("/artifacts", d)
	assert.Equal(t, filepath.Join("/artifacts", "outages", "everest-pxc-"+r.start.UTC().Format("150405")+"-1"), dir)
	assert.False(t, r.podsDue(), "saved once already")
	r.start = time.Now().Add(-2 * savePodsAfter)
	assert.True(t, r.podsDue(), "and again a while later")
	assert.Empty(t, r.podsSaved("", d), "nowhere to save to")

	r.end(&WriterStats{})
	assert.Zero(t, r.saves, "a new run saves anew")
}
