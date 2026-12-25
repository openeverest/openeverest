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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// State is what a phase is checked against: every object of the cluster,
// and what identifies each database, taken just before the phase runs.
//
//	before := framework.Capture(ctx, t, cluster, dbs, rows, artifacts)
//	... run the phase ...
//	framework.AssertUnchanged(ctx, t, before, framework.KeptAll, allowed...)
type State struct {
	Cluster   *ClusterSnapshot
	Databases *Snapshot

	c         *Cluster
	dbs       []*Database
	rows      Rows
	artifacts string
}

// Capture records the state of the cluster and of dbs, reading rows back,
// and writes it as before-*.json to the test's directory of artifacts,
// where AssertUnchanged writes after-*.json.
func Capture(ctx context.Context, tb testing.TB, c *Cluster, dbs []*Database, rows Rows, artifacts string) *State {
	tb.Helper()
	s := &State{c: c, dbs: dbs, rows: rows}
	if artifacts != "" {
		// After goes next to before, though a subtest may take it.
		s.artifacts = filepath.Join(artifacts, strings.ReplaceAll(tb.Name(), "/", "_"))
	}
	var err error
	if s.Databases, err = TakeSnapshot(ctx, c, dbs, rows); err != nil {
		tb.Fatalf("snapshot the databases: %v", err)
	}
	if s.Cluster, err = SnapshotCluster(ctx, c); err != nil {
		tb.Fatalf("snapshot the cluster: %v", err)
	}
	s.write(tb, "before")
	return s
}

func (s *State) write(tb testing.TB, name string) {
	tb.Helper()
	if s.artifacts == "" {
		return
	}
	dir := s.artifacts
	if err := os.MkdirAll(dir, 0o750); err != nil {
		tb.Logf("write the %s state: %v", name, err)
		return
	}
	for file, w := range map[string]interface{ Write(file string) error }{
		name + "-cluster.json":   s.Cluster,
		name + "-databases.json": s.Databases,
	} {
		if err := w.Write(filepath.Join(dir, file)); err != nil {
			tb.Logf("write the %s state: %v", name, err)
		}
	}
}

// AssertUnchanged captures the state again, and fails t for every change
// since before: to what keep says each database must keep, and to any
// object of the cluster no Allow allows.
func AssertUnchanged(ctx context.Context, tb testing.TB, before *State, keep Kept, allow ...Allow) {
	tb.Helper()
	after := &State{c: before.c, dbs: before.dbs, rows: before.rows, artifacts: before.artifacts}
	var err error
	if after.Databases, err = TakeSnapshot(ctx, before.c, before.dbs, before.rows); err != nil {
		tb.Fatalf("snapshot the databases: %v", err)
	}
	if after.Cluster, err = SnapshotCluster(ctx, before.c); err != nil {
		tb.Fatalf("snapshot the cluster: %v", err)
	}
	after.write(tb, "after")
	for _, d := range Diff(before.Databases, after.Databases, keep) {
		tb.Errorf("database %s", d)
	}
	if keep.Pods {
		for _, k := range KnownRestarts(before.Databases, after.Databases) {
			tb.Logf("known failure, database %s", k)
		}
	}
	for _, d := range DiffCluster(before.Cluster, after.Cluster, allow...) {
		tb.Errorf("object %s", d)
	}
	tb.Logf("compared %d objects and %d databases, %s apart",
		len(after.Cluster.Objects), len(after.Databases.Databases),
		after.Cluster.Taken.Sub(before.Cluster.Taken).Round(time.Second),
	)
}
