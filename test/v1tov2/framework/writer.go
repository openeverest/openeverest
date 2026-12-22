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
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// OutageFailures is how many writes in a row must fail for the writer to
// count an outage: one failed write is noise, not an outage.
const OutageFailures = 3

// transportRetries is how often a write is retried when kubectl couldn't
// reach the client pod, before it counts as failed.
const transportRetries = 3

// WriterStats is what a background writer saw.
type WriterStats struct {
	// Token tells the writer's rows from those of every other writer.
	Token string `json:"token"`
	// Writes is how many writes the database acknowledged.
	Writes int `json:"writes"`
	// Errors is how many writes the database failed.
	Errors int `json:"errors"`
	// TransportErrors is how many times kubectl couldn't reach the client
	// pod; the write was retried, and only counts as failed if every retry
	// did.
	TransportErrors int `json:"transportErrors"`
	// LastError is the last failure.
	LastError string `json:"lastError,omitempty"`
	// Rejected are the failed writes the database answered with an error,
	// rather than ones kubectl couldn't deliver.
	Rejected int `json:"rejected"`
	// Stray are the rejected writes outside an outage: scattered failures.
	Stray int `json:"stray"`
	// Outages are the runs of OutageFailures or more failed writes.
	Outages []Outage `json:"outages,omitempty"`
	// Acknowledged are the sequence numbers the database acknowledged.
	Acknowledged []int `json:"acknowledged"`
}

// Outage is a run of failed writes.
type Outage struct {
	Start    time.Time     `json:"start"`
	Duration time.Duration `json:"duration"`
	Failures int           `json:"failures"`
	// FirstError and LastError are the outage's first and last failures,
	// what the database answered when it went and before it came back.
	FirstError string `json:"firstError,omitempty"`
	LastError  string `json:"lastError,omitempty"`
}

// ErrorRate is the share of writes that failed.
func (s WriterStats) ErrorRate() float64 {
	if n := s.Writes + s.Errors; n > 0 {
		return float64(s.Errors) / float64(n)
	}
	return 0
}

// LongestOutage is the longest outage, 0 without one.
func (s WriterStats) LongestOutage() time.Duration {
	var d time.Duration
	for _, o := range s.Outages {
		d = max(d, o.Duration)
	}
	return d
}

// String summarizes the stats for a log.
func (s WriterStats) String() string {
	return fmt.Sprintf("%d writes, %d failed (%.1f%%; %d rejected, %d outside outages), %d transport errors, %d outages (longest %s)",
		s.Writes, s.Errors, 100*s.ErrorRate(), s.Rejected, s.Stray, s.TransportErrors, len(s.Outages), s.LongestOutage(),
	)
}

// Writers write to every database in the background while a phase of the
// tool runs, through the client endpoint with the v1 credentials, as an
// application would. They tell whether the phase interrupted the databases,
// and VerifyWrites tells whether every acknowledged write survived.
type Writers struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	stats  map[string]*WriterStats
}

// StartWriters starts a writer per database, each writing a row every
// interval under a token of its own, which name (the scenario) and the
// time make unique: rows of an earlier run can't pass for this one's.
func StartWriters(ctx context.Context, c *Cluster, dbs []*Database, name string, interval time.Duration) *Writers {
	ctx, cancel := context.WithCancel(ctx)
	ws := &Writers{cancel: cancel, stats: make(map[string]*WriterStats)}
	w := &Workload{Cluster: c}
	token := newToken(name)
	for _, d := range dbs {
		st := &WriterStats{Token: token}
		ws.stats[d.Key()] = st
		ws.wg.Go(func() { ws.write(ctx, w, d, st, interval) })
	}
	return ws
}

// tokens counts the tokens newToken made, so that two made in the same
// nanosecond differ.
var tokens atomic.Int64 //nolint:gochecknoglobals // a counter of the process.

// newToken returns a writer token for the scenario name, unique to the
// call: the name, cut to 40 characters, the time and a counter.
func newToken(name string) string {
	return fmt.Sprintf("%.40s-%s%s", name, strconv.FormatInt(time.Now().UnixNano(), 36), strconv.FormatInt(tokens.Add(1), 36))
}

// Stop stops the writers and returns what each saw, by database.
func (ws *Writers) Stop() map[string]WriterStats {
	ws.cancel()
	ws.wg.Wait()
	ws.mu.Lock()
	defer ws.mu.Unlock()
	out := make(map[string]WriterStats, len(ws.stats))
	for k, v := range ws.stats {
		s := *v
		s.Acknowledged = slices.Clone(v.Acknowledged)
		s.Outages = slices.Clone(v.Outages)
		out[k] = s
	}
	return out
}

// WaitWrites waits until every writer has had one more write acknowledged
// than when it was called. Call it before a phase, so that the writers are
// known to be writing, and after it, so that every database is known to
// take writes again.
func (ws *Writers) WaitWrites(ctx context.Context, timeout time.Duration) error {
	ws.mu.Lock()
	since := make(map[string]int, len(ws.stats))
	for k, v := range ws.stats {
		since[k] = v.Writes
	}
	ws.mu.Unlock()
	return Eventually(ctx, timeout, time.Second, "a write to every database", func() error {
		ws.mu.Lock()
		defer ws.mu.Unlock()
		for k, v := range ws.stats {
			if v.Writes <= since[k] {
				if v.LastError != "" {
					return fmt.Errorf("%s takes no write: %s", k, v.LastError)
				}
				return fmt.Errorf("%s took no write yet", k)
			}
		}
		return nil
	})
}

func (ws *Writers) write(ctx context.Context, w *Workload, d *Database, st *WriterStats, interval time.Duration) {
	var run failureRun
	t := time.NewTicker(interval)
	defer t.Stop()
	for seq := 1; ; seq++ {
		start := time.Now()
		var err error
		transport := 0
		for range transportRetries {
			if err = w.Append(ctx, d, st.Token, seq); err == nil || !errors.Is(err, ErrTransport) {
				break
			}
			transport++
		}
		if ctx.Err() != nil {
			ws.mu.Lock()
			run.end(st)
			ws.mu.Unlock()
			return
		}
		ws.mu.Lock()
		st.TransportErrors += transport
		if err != nil {
			st.Errors++
			st.LastError = err.Error()
			rejected := !errors.Is(err, ErrTransport)
			if rejected {
				st.Rejected++
			}
			run.fail(start, err, rejected)
			if run.podsDue() {
				dir := run.podsSaved(w.Cluster.Artifacts, d)
				ws.wg.Go(func() { SavePods(context.WithoutCancel(ctx), w.Cluster, d, dir) })
			}
		} else {
			st.Writes++
			st.Acknowledged = append(st.Acknowledged, seq)
			run.end(st)
		}
		ws.mu.Unlock()
		select {
		case <-ctx.Done():
			ws.mu.Lock()
			run.end(st)
			ws.mu.Unlock()
			return
		case <-t.C:
		}
	}
}

// savePodsAfter is how long a run of failed writes lasts before the writer
// saves the state and logs of the database's pods, and then again every
// savePodsAfter while it lasts. The diagnostics taken at the end of a run
// can't tell why an outage lasted: kubectl keeps the logs of a container's
// last two runs alone.
const savePodsAfter = 2 * time.Minute

// failureRun is a run of failed writes in a row.
type failureRun struct {
	start    time.Time
	failures int
	rejected int
	first    string
	last     string
	saves    int
}

func (r *failureRun) fail(at time.Time, err error, rejected bool) {
	if r.failures == 0 {
		r.start = at
		r.first = errSummary(err)
	}
	r.last = errSummary(err)
	r.failures++
	if rejected {
		r.rejected++
	}
}

// podsDue tells whether the run has lasted long enough to save the
// database's pods (again).
func (r *failureRun) podsDue() bool {
	return r.failures > 0 && time.Since(r.start) >= time.Duration(r.saves+1)*savePodsAfter
}

// podsSaved counts a save of the pods and returns the directory under
// artifacts it goes to, empty when artifacts is.
func (r *failureRun) podsSaved(artifacts string, d *Database) string {
	r.saves++
	if artifacts == "" {
		return ""
	}
	return filepath.Join(artifacts, "outages", fmt.Sprintf("%s-%s-%s-%d",
		d.Namespace, d.Name, r.start.UTC().Format("150405"), r.saves,
	))
}

// errSummary is err's message without the command that failed, which
// every failed write repeats: what the database answered.
func errSummary(err error) string {
	s := err.Error()
	if _, after, ok := strings.Cut(s, ": exit status "); ok {
		return "exit status " + after
	}
	return s
}

// end ends the run, as an outage when it is long enough, and otherwise
// as stray rejected writes.
func (r *failureRun) end(st *WriterStats) {
	switch {
	case r.failures >= OutageFailures:
		st.Outages = append(st.Outages, Outage{
			Start: r.start, Duration: time.Since(r.start), Failures: r.failures,
			FirstError: r.first, LastError: r.last,
		})
	case r.failures > 0:
		st.Stray += r.rejected
	}
	*r = failureRun{}
}

// VerifyWrites checks that every write each writer had acknowledged reads
// back, with one query per database, through the client endpoint.
func VerifyWrites(ctx context.Context, c *Cluster, dbs []*Database, stats map[string]WriterStats) error {
	w := &Workload{Cluster: c}
	var errs []error
	for _, d := range dbs {
		st := stats[d.Key()]
		if st.Writes == 0 {
			errs = append(errs, fmt.Errorf("%s: no write was acknowledged", d.Key()))
			continue
		}
		var got map[int]bool
		err := Eventually(ctx, 2*time.Minute, 5*time.Second, "read the writes of "+d.Key(), func() error {
			var err error
			got, err = w.Sequence(ctx, d, st.Token)
			return err
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var lost []int
		for _, seq := range st.Acknowledged {
			if !got[seq] {
				lost = append(lost, seq)
			}
		}
		if len(lost) > 0 {
			errs = append(errs, fmt.Errorf("%s lost %d of %d acknowledged writes of %s: %v",
				d.Key(), len(lost), len(st.Acknowledged), st.Token, lost,
			))
		}
	}
	return errors.Join(errs...)
}

// Budget is how much a phase may interrupt a database. The zero Budget,
// NoOutage's, allows no failed write at all.
type Budget struct {
	// Outage is the longest outage allowed: a run of OutageFailures or
	// more failed writes, such as while a single-node database's pod
	// restarts.
	Outage time.Duration
	// Stray is how many writes the database may reject outside an
	// outage.
	Stray int
	// ErrorRate is the largest share of failed writes allowed, of every
	// kind and in or out of outages, from 0 to 1.
	ErrorRate float64
}

// OutageBudget is the Budget of a phase for a database: a phase that rolls
// pods budgets by topology.
type OutageBudget func(d *Database) Budget

// NoOutage is the budget of a phase that must not interrupt any database:
// every write must succeed.
func NoOutage(*Database) Budget { return Budget{} }

// CheckOutages logs what each writer saw, every outage with its duration,
// and fails tb for each database over its budget.
func CheckOutages(tb testing.TB, dbs []*Database, stats map[string]WriterStats, budget OutageBudget) {
	tb.Helper()
	for _, d := range dbs {
		st, ok := stats[d.Key()]
		if !ok {
			tb.Errorf("writer %s: no stats", d.Key())
			continue
		}
		tb.Logf("writer %s: %s", d.Key(), st)
		for _, o := range st.Outages {
			tb.Logf("writer %s: outage of %s (%d failed writes) from %s: first %q, last %q", d.Key(),
				o.Duration.Round(time.Second), o.Failures, o.Start.Format(time.TimeOnly), o.FirstError, o.LastError,
			)
		}
		b := budget(d)
		if len(st.Outages) > 0 && (b.Outage == 0 || st.LongestOutage() > b.Outage) {
			tb.Errorf("writer %s: outage of %s, over the budget of %s: %s",
				d.Key(), st.LongestOutage().Round(time.Second), b.Outage, st.LastError,
			)
		}
		if st.Stray > b.Stray {
			tb.Errorf("writer %s: the database rejected %d writes outside an outage, over the budget of %d: %s",
				d.Key(), st.Stray, b.Stray, st.LastError,
			)
		}
		if st.ErrorRate() > b.ErrorRate {
			tb.Errorf("writer %s: %.1f%% of writes failed, over the budget of %.1f%%: %s",
				d.Key(), 100*st.ErrorRate(), 100*b.ErrorRate, st.LastError,
			)
		}
	}
}
