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

//go:build e2e

package v1tov2_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/adopt"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// The provider bugs the point-in-time recovery checks find: a target
// between the handover and v2's first full backup is admitted and the
// restore stays Pending, and PSMDB's window starts at v1's backup.
const (
	psmdbPITRIssue = "https://github.com/openeverest/provider-percona-server-mongodb/issues/206"
	pxcPITRIssue   = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/99"
)

// The markers that tell where a point-in-time recovery stopped: m0
// written before the handover, m1 after v2's first full backup, and m2
// after the recovery target.
const (
	m0 = iota
	m1
	m2
)

// gapTimeout is how long a restore to a point v2 can't recover to may take
// to fail.
const gapTimeout = 5 * time.Minute

// writeMarker writes marker seq to d.
func writeMarker(ctx context.Context, t *testing.T, d *framework.Database, seq int) {
	t.Helper()
	w := &framework.Workload{Cluster: cluster}
	require.NoError(t, framework.Eventually(ctx, 2*time.Minute, 5*time.Second, fmt.Sprintf("write marker m%d to %s", seq, d.Key()), func() error {
		return w.WriteMarker(ctx, d, seq)
	}))
}

// checkPITR checks the point-in-time recovery of the adopted database d,
// as adopt reported it in rep, P1's checks a to c:
//
//	a) v2's window starts after the handover;
//	b) a target between the handover and v2's first full backup is
//	   refused, or the restore fails within gapTimeout: it never hangs;
//	c) a recovery to a point after v2's first full backup has the rows
//	   written up to it, m0 and m1, and none after, m2.
func checkPITR(ctx context.Context, t *testing.T, d *framework.Database, rep adopt.Result) {
	t.Helper()
	require.NotNil(t, rep.HandoverAt, "%s: adopt reported no handover time", d.Key())
	require.NotNil(t, rep.FirstV2BackupAt, "%s: adopt reported no first v2 backup", d.Key())
	handover, first := rep.HandoverAt.Time, rep.FirstV2BackupAt.Time
	require.True(t, first.After(handover), "%s: the first v2 backup, %s, isn't after the handover, %s", d.Key(), first, handover)

	t.Run("a: the window starts after the handover", func(t *testing.T) {
		window := waitWindow(ctx, t, d, time.Time{})
		check := func() error {
			if window.earliest.Before(handover) {
				return fmt.Errorf("%w: the earliest restorable time, %s, is before the handover, %s", errWindowEarly, window.earliest, handover)
			}
			return nil
		}
		switch d.Engine {
		case framework.PSMDB:
			expectFailure(t, psmdbPITRIssue, errWindowEarly, check)
		case framework.PXC:
			expectFailure(t, pxcPITRIssue, errWindowEarly, check)
		case framework.PostgreSQL:
			assert.NoError(t, check(), d.Key())
		}
	})

	t.Run("b: a target in the gap never hangs", func(t *testing.T) {
		target := handover.Add(first.Sub(handover) / 2)
		// Admission refuses a target after the latest restorable time
		// too, and that refusal says nothing about the gap: wait for the
		// window to reach the target, so that only the gap can refuse it.
		waitWindow(ctx, t, d, target)
		check := func() error { return restoreInGap(ctx, d, target) }
		switch d.Engine {
		case framework.PSMDB:
			expectFailure(t, psmdbPITRIssue, errPending, check)
		case framework.PXC:
			expectFailure(t, pxcPITRIssue, errPending, check)
		case framework.PostgreSQL:
			assert.NoError(t, check(), d.Key())
		}
	})

	t.Run("c: a recovery after the first v2 backup", func(t *testing.T) {
		writeMarker(ctx, t, d, m1)
		time.Sleep(2 * time.Second)
		target := time.Now().Truncate(time.Second)
		time.Sleep(2 * time.Second)
		writeMarker(ctx, t, d, m2)
		waitWindow(ctx, t, d, target)
		check := func() error { return recoverTo(ctx, d, target) }
		if d.Engine == framework.PXC {
			expectFailure(t, pxcRestoreIssue, errOOMKilled, check)
			return
		}
		assert.NoError(t, check(), d.Key())
	})
}

// shortenOplogSpan has PBM slice the oplog of d every minute rather than
// every ten, so that the recovery window reaches a target sooner.
func shortenOplogSpan(ctx context.Context, t *testing.T, d *framework.Database) {
	t.Helper()
	if d.Engine != framework.PSMDB {
		return
	}
	err := framework.Eventually(ctx, time.Minute, 2*time.Second, "shorten the oplog span of "+d.Key(), func() error {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		if err != nil {
			return err
		}
		storages, _, _ := unstructured.NestedSlice(in.Object, "spec", "backup", "storages")
		for i, s := range storages {
			m, ok := s.(map[string]any)
			if !ok {
				continue
			}
			if enabled, _, _ := unstructured.NestedBool(m, "pitr", "enabled"); enabled {
				if err := unstructured.SetNestedField(m, "1", "pitr", "parameters", "oplogSpanMin"); err != nil {
					return err
				}
				storages[i] = m
			}
		}
		if err := unstructured.SetNestedSlice(in.Object, storages, "spec", "backup", "storages"); err != nil {
			return err
		}
		return cluster.Client.Update(ctx, in)
	})
	require.NoError(t, err)
}

// pitrWindow is the point-in-time recovery window an Instance reports.
type pitrWindow struct {
	earliest, latest time.Time
}

// waitWindow waits until the Instance of d reports its recovery window
// available, up to after, and returns it. PBM slices the oplog every ten
// minutes, so the wait is long.
func waitWindow(ctx context.Context, t *testing.T, d *framework.Database, after time.Time) pitrWindow {
	t.Helper()
	var w pitrWindow
	err := framework.Eventually(ctx, 15*time.Minute, 15*time.Second, "the recovery window of "+d.Key(), func() error {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		if err != nil {
			return err
		}
		pitr := storagePITR(in, d.BackupStorage)
		state, _, _ := unstructured.NestedString(pitr, "state")
		if state != "Available" {
			msg, _, _ := unstructured.NestedString(pitr, "message")
			return fmt.Errorf("the window is %q: %s", state, msg)
		}
		w.earliest = timeAt(pitr, "earliestRestorableTime")
		w.latest = timeAt(pitr, "latestRestorableTime")
		if w.latest.Before(after) {
			return fmt.Errorf("the window ends at %s, before %s", w.latest, after)
		}
		return nil
	})
	require.NoError(t, err)
	return w
}

// storagePITR returns the point-in-time recovery status of storage on the
// Instance in.
func storagePITR(in *unstructured.Unstructured, storage string) map[string]any {
	pitr, _, _ := unstructured.NestedMap(storageStatus(in, storage), "pitr")
	return pitr
}

// storageStatus returns the status of storage on the Instance in.
func storageStatus(in *unstructured.Unstructured, storage string) map[string]any {
	storages, _, _ := unstructured.NestedSlice(in.Object, "status", "backup", "storages")
	for _, s := range storages {
		if m, ok := s.(map[string]any); ok && m["name"] == storage {
			return m
		}
	}
	return nil
}

func timeAt(obj map[string]any, field string) time.Time {
	s, _, _ := unstructured.NestedString(obj, field)
	at, _ := time.Parse(time.RFC3339, s)
	return at
}

// pitrRestore returns a Restore of d to target.
func pitrRestore(d *framework.Database, name string, target time.Time) *unstructured.Unstructured {
	r := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"instanceRef": map[string]any{"name": d.Name},
			"dataSource": map[string]any{
				"type": "PointInTime",
				"pointInTime": map[string]any{
					"source":         map[string]any{"storageRef": map[string]any{"name": d.BackupStorage}},
					"recoveryTarget": "date",
					"date":           target.UTC().Format(time.RFC3339),
				},
			},
		},
	}}
	r.SetGroupVersionKind(restoreGVK)
	r.SetNamespace(d.Namespace)
	r.SetName(name)
	return r
}

// The failures the provider bugs cause, which expectFailure expects.
var (
	// errPending is a restore that neither failed nor ran.
	errPending = errors.New("the restore hangs")
	// errWindowEarly is a recovery window that starts before the
	// handover, from v1's backups.
	errWindowEarly = errors.New("the window starts before the handover")
	// errOOMKilled is a restore whose job was OOMKilled.
	errOOMKilled = errors.New("the restore job was OOMKilled")
)

// jobFailed matches the message of a restore whose job failed.
var jobFailed = regexp.MustCompile(`job (\S+) failed`)

// restoreFailure returns the error of a restore of d that failed with
// msg: errOOMKilled when a pod of the job it names was OOMKilled.
func restoreFailure(ctx context.Context, d *framework.Database, msg string) error {
	err := fmt.Errorf("the restore failed: %s", msg)
	m := jobFailed.FindStringSubmatch(msg)
	if m == nil {
		return err
	}
	pods := &corev1.PodList{}
	if lerr := cluster.Client.List(ctx, pods, client.InNamespace(d.Namespace), client.MatchingLabels{"job-name": m[1]}); lerr != nil {
		return fmt.Errorf("%w (list the pods of the job %s: %w)", err, m[1], lerr)
	}
	for _, p := range pods.Items {
		for _, cs := range p.Status.ContainerStatuses {
			for _, term := range []*corev1.ContainerStateTerminated{cs.State.Terminated, cs.LastTerminationState.Terminated} {
				if term != nil && term.Reason == "OOMKilled" {
					return fmt.Errorf("%w: pod %s: %w", errOOMKilled, p.Name, err)
				}
			}
		}
	}
	return err
}

// restoreInGap restores d to target, between its handover and v2's first
// full backup, where v2 has nothing to recover from. The restore must be
// refused, or fail within gapTimeout. It deletes the restore once done.
func restoreInGap(ctx context.Context, d *framework.Database, target time.Time) error {
	r := pitrRestore(d, d.Name+"-gap", target)
	if err := cluster.Client.Create(ctx, r); err != nil {
		if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) || strings.Contains(err.Error(), "denied the request") {
			return nil
		}
		return err
	}
	defer func() {
		_ = cluster.Client.Delete(context.WithoutCancel(ctx), r)
	}()
	var state, msg string
	err := framework.Eventually(ctx, gapTimeout, 10*time.Second, "the restore of "+d.Key()+" to "+target.String(), func() error {
		got, err := framework.Get(ctx, cluster.Client, restoreGVK, d.Namespace, r.GetName())
		if err != nil {
			return err
		}
		state, _, _ = unstructured.NestedString(got.Object, "status", "state")
		msg, _, _ = unstructured.NestedString(got.Object, "status", "message")
		if state == "Failed" || state == "Succeeded" {
			return nil
		}
		return fmt.Errorf("the restore is %q: %s", state, msg)
	})
	switch {
	case err != nil:
		return fmt.Errorf("%w after %s: %q: %s", errPending, gapTimeout, state, msg)
	case state == "Succeeded":
		return fmt.Errorf("the restore to %s, before v2's first full backup, succeeded: from what?", target)
	default:
		return nil
	}
}

// recoverTo restores d to target and checks it holds m0 and m1, written
// before target, and not m2, written after.
func recoverTo(ctx context.Context, d *framework.Database, target time.Time) error {
	r := pitrRestore(d, d.Name+"-pitr", target)
	if err := cluster.Client.Create(ctx, r); err != nil {
		return err
	}
	var failed error
	err := framework.Eventually(ctx, 20*time.Minute, 10*time.Second, "the restore of "+d.Key()+" to "+target.String(), func() error {
		got, err := framework.Get(ctx, cluster.Client, restoreGVK, d.Namespace, r.GetName())
		if err != nil {
			return err
		}
		switch s, _, _ := unstructured.NestedString(got.Object, "status", "state"); s {
		case "Succeeded":
			return nil
		case "Failed":
			msg, _, _ := unstructured.NestedString(got.Object, "status", "message")
			failed = restoreFailure(ctx, d, msg)
			return nil
		default:
			return fmt.Errorf("the restore is %q", s)
		}
	})
	if err != nil {
		return err
	}
	if failed != nil {
		return failed
	}
	w := &framework.Workload{Cluster: cluster}
	return framework.Eventually(ctx, 10*time.Minute, 10*time.Second, "read the markers of "+d.Key(), func() error {
		seqs, err := w.Markers(ctx, d)
		if err != nil {
			return err
		}
		if !seqs[m0] || !seqs[m1] || seqs[m2] {
			return fmt.Errorf("after the recovery to %s the markers are %v, want m0 and m1, not m2", target, seqs)
		}
		return nil
	})
}

// checkNoV2Imports checks no External Backup lies under the v2 path of an
// Instance of dbs: those are v2's own backups, which adopt never converts
// (P1 e).
func checkNoV2Imports(ctx context.Context, t *testing.T, dbs []*framework.Database) {
	t.Helper()
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(backupGVK.GroupVersion().WithKind(backupGVK.Kind + "List"))
	for _, ns := range namespacesOf(dbs) {
		require.NoError(t, cluster.Client.List(ctx, l, client.InNamespace(ns)))
		for _, d := range dbs {
			if d.Namespace != ns {
				continue
			}
			in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
			require.NoError(t, err)
			dir := fmt.Sprintf("/backups/%s/%s/%s/", d.Namespace, d.Name, in.GetUID())
			if loc, _, _ := unstructured.NestedString(storageStatus(in, d.BackupStorage), "location"); loc != "" {
				dir = "/" + strings.Trim(loc, "/") + "/"
			}
			for _, b := range l.Items {
				path, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
				assert.NotContains(t, "/"+strings.Trim(path, "/")+"/", dir, "%s: the External Backup %s is v2's own backup", d.Key(), b.GetName())
			}
		}
	}
}

// namespacesOf returns the namespaces of dbs, once each.
func namespacesOf(dbs []*framework.Database) []string {
	var out []string
	for _, d := range dbs {
		if !strings.Contains(" "+strings.Join(out, " ")+" ", " "+d.Namespace+" ") {
			out = append(out, d.Namespace)
		}
	}
	return out
}
