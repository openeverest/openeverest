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
	"fmt"
	"strconv"
	"sync"
	"time"
)

// WriterStats is what a background writer saw.
type WriterStats struct {
	// Writes is how many writes the database acknowledged.
	Writes int `json:"writes"`
	// Errors is how many failed.
	Errors int `json:"errors"`
	// LastError is the last failure.
	LastError string `json:"lastError,omitempty"`
	// LongestOutage is the longest time between a failed write and the next
	// acknowledged one.
	LongestOutage time.Duration `json:"longestOutage"`
	// FirstID and LastID are the ids of the first and last acknowledged
	// rows.
	FirstID int `json:"firstId"`
	LastID  int `json:"lastId"`
}

// Writers write to every database in the background while a phase of the
// tool runs, through the client endpoint with the v1 credentials, as an
// application would. They tell whether the phase interrupted the databases,
// and Verify tells whether every acknowledged write survived.
type Writers struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	stats  map[string]*WriterStats
}

// writerFirstID is the first row id the writers use, above the rows that
// scenarios write themselves.
const writerFirstID = 100000

// StartWriters starts a writer per database, each writing a row every
// interval.
func StartWriters(ctx context.Context, c *Cluster, dbs []*Database, interval time.Duration) *Writers {
	ctx, cancel := context.WithCancel(ctx)
	ws := &Writers{cancel: cancel, stats: make(map[string]*WriterStats)}
	w := &Workload{Cluster: c}
	for _, d := range dbs {
		st := &WriterStats{}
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
		out[k] = *v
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
	var failingSince time.Time
	t := time.NewTicker(interval)
	defer t.Stop()
	for id := writerFirstID; ; id++ {
		err := w.Write(ctx, d, id, "w"+strconv.Itoa(id))
		if ctx.Err() != nil {
			return
		}
		ws.mu.Lock()
		switch {
		case err != nil:
			st.Errors++
			st.LastError = err.Error()
			if failingSince.IsZero() {
				failingSince = time.Now()
			}
		default:
			st.Writes++
			if st.FirstID == 0 {
				st.FirstID = id
			}
			st.LastID = id
			if !failingSince.IsZero() {
				st.LongestOutage = max(st.LongestOutage, time.Since(failingSince))
				failingSince = time.Time{}
			}
		}
		ws.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// VerifyWrites checks that the first and the last row each writer had
// acknowledged read back, through the client endpoint.
func VerifyWrites(ctx context.Context, c *Cluster, dbs []*Database, stats map[string]WriterStats) error {
	w := &Workload{Cluster: c}
	for _, d := range dbs {
		st := stats[d.Key()]
		if st.Writes == 0 {
			return fmt.Errorf("%s: no write was acknowledged", d.Key())
		}
		for _, id := range []int{st.FirstID, st.LastID} {
			got, err := w.Read(ctx, d, id)
			if err != nil {
				return fmt.Errorf("%s: read row %d: %w", d.Key(), id, err)
			}
			if want := "w" + strconv.Itoa(id); got != want {
				return fmt.Errorf("%s: row %d reads %q, want %q", d.Key(), id, got, want)
			}
		}
	}
	return nil
}
