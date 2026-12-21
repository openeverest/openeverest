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
	"slices"
	"strconv"
	"sync"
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
	return fmt.Sprintf("%d writes, %d failed (%.1f%%), %d transport errors, %d outages (longest %s)",
		s.Writes, s.Errors, 100*s.ErrorRate(), s.TransportErrors, len(s.Outages), s.LongestOutage(),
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
	token := fmt.Sprintf("%.40s-%s", name, strconv.FormatInt(time.Now().UnixNano(), 36))
	for _, d := range dbs {
		st := &WriterStats{Token: token}
		ws.stats[d.Key()] = st
		ws.wg.Go(func() { ws.write(ctx, w, d, st, interval) })
	}
	return ws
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
	var failing []time.Time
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
			return
		}
		ws.mu.Lock()
		st.TransportErrors += transport
		if err != nil {
			st.Errors++
			st.LastError = err.Error()
			failing = append(failing, start)
		} else {
			st.Writes++
			st.Acknowledged = append(st.Acknowledged, seq)
			if len(failing) >= OutageFailures {
				st.Outages = append(st.Outages, Outage{Start: failing[0], Duration: time.Since(failing[0]), Failures: len(failing)})
			}
			failing = nil
		}
		ws.mu.Unlock()
		select {
		case <-ctx.Done():
			ws.mu.Lock()
			if len(failing) >= OutageFailures {
				st.Outages = append(st.Outages, Outage{Start: failing[0], Duration: time.Since(failing[0]), Failures: len(failing)})
			}
			ws.mu.Unlock()
			return
		case <-t.C:
		}
	}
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

// OutageBudget is the longest outage a phase may cause a database: 0 for
// none. A phase that rolls pods budgets by topology, as a single-node
// database is down while its one pod restarts.
type OutageBudget func(d *Database) time.Duration

// NoOutage is the budget of a phase that must not interrupt any database.
func NoOutage(*Database) time.Duration { return 0 }

// CheckOutages logs what each writer saw, and fails tb for each database
// with an outage longer than its budget. An outage is reported, with its
// duration, whether or not it is within budget.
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
			tb.Logf("writer %s: outage of %s (%d failed writes) from %s", d.Key(),
				o.Duration.Round(time.Second), o.Failures, o.Start.Format(time.TimeOnly),
			)
		}
		if b, longest := budget(d), st.LongestOutage(); len(st.Outages) > 0 && longest > b {
			tb.Errorf("writer %s: outage of %s, over the budget of %s: %s", d.Key(), longest.Round(time.Second), b, st.LastError)
		}
	}
}
