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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// scheduleLead is the least time between moving the schedules and the time
// they run: the providers apply the change to the engines first.
const scheduleLead = 2 * time.Minute

// scheduledBackupTimeout bounds a scheduled backup, from the time its
// schedule runs.
const scheduledBackupTimeout = 15 * time.Minute

// engineBackupKinds are, by engine, the kinds of the operators' backups.
//
//nolint:gochecknoglobals // read-only.
var engineBackupKinds = map[framework.Engine]string{
	framework.PXC:        "PerconaXtraDBClusterBackup",
	framework.PSMDB:      "PerconaServerMongoDBBackup",
	framework.PostgreSQL: "PerconaPGBackup",
}

// checkScheduledBackups checks that the schedule each database had under
// v1 runs under v2: the first scheduled backup after adoption succeeds,
// and its provider mirrors it, as the engine's scheduler took it, into a
// Backup under the schedule's name. The fixture's schedules run once a
// year, so that none runs during the suite: this moves them all to the
// same time a few minutes ahead, on their Instances, as a user would.
func checkScheduledBackups(ctx context.Context, t *testing.T) {
	t.Helper()
	at := time.Now().UTC().Add(scheduleLead).Truncate(time.Minute).Add(time.Minute)
	cron := fmt.Sprintf("%d %d * * *", at.Minute(), at.Hour())
	since := time.Now().Add(-time.Second)
	var dbs []*framework.Database
	for _, d := range installation.Databases {
		if d.BackupStorage == "" {
			continue
		}
		require.NoError(t, setScheduleCron(ctx, d, cron), "%s: move the schedule %s", d.Key(), d.ScheduleName())
		dbs = append(dbs, d)
	}
	if len(dbs) == 0 {
		t.Skip("no database is backed up on a schedule")
	}
	t.Logf("the schedules run at %s (%q)", at.Format(time.TimeOnly), cron)
	for _, d := range dbs {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			checkScheduledBackup(ctx, t, d, since, time.Until(at)+scheduledBackupTimeout)
		})
	}
}

// setScheduleCron sets the cron of d's schedule on its Instance.
func setScheduleCron(ctx context.Context, d *framework.Database, cron string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		if err != nil {
			return err
		}
		storages, _, err := unstructured.NestedSlice(in.Object, "spec", "backup", "storages")
		if err != nil {
			return err
		}
		found := false
		for _, s := range storages {
			st, ok := s.(map[string]any)
			if !ok {
				continue
			}
			schedules, _, _ := unstructured.NestedSlice(st, "schedules")
			for _, sch := range schedules {
				if m, ok := sch.(map[string]any); ok && m["name"] == d.ScheduleName() {
					m["cron"] = cron
					found = true
				}
			}
			if err := unstructured.SetNestedSlice(st, schedules, "schedules"); err != nil {
				return err
			}
		}
		if !found {
			return fmt.Errorf("the Instance has no schedule %s: %v", d.ScheduleName(), storages)
		}
		if err := unstructured.SetNestedSlice(in.Object, storages, "spec", "backup", "storages"); err != nil {
			return err
		}
		return cluster.Client.Update(ctx, in)
	})
}

// checkScheduledBackup waits for the first Backup of d's schedule created
// since then to succeed, and checks the provider mirrored it: a backup of
// the engine by the same name, to the schedule's storage.
func checkScheduledBackup(ctx context.Context, t *testing.T, d *framework.Database, since time.Time, timeout time.Duration) {
	t.Helper()
	var b *unstructured.Unstructured
	var state, msg string
	err := framework.Eventually(ctx, timeout, 10*time.Second, "a backup of the schedule "+d.ScheduleName(), func() error {
		l := &unstructured.UnstructuredList{}
		l.SetGroupVersionKind(backupGVK.GroupVersion().WithKind(backupGVK.Kind + "List"))
		if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace)); err != nil {
			return err
		}
		b = nil
		for i := range l.Items {
			it := &l.Items[i]
			schedule, _, _ := unstructured.NestedString(it.Object, "spec", "scheduleName")
			if schedule != d.ScheduleName() || it.GetCreationTimestamp().Time.Before(since.Truncate(time.Second)) {
				continue
			}
			if b == nil || it.GetCreationTimestamp().Time.Before(b.GetCreationTimestamp().Time) {
				b = it
			}
		}
		if b == nil {
			return fmt.Errorf("no Backup of the schedule %s yet", d.ScheduleName())
		}
		state, _, _ = unstructured.NestedString(b.Object, "status", "state")
		msg, _, _ = unstructured.NestedString(b.Object, "status", "message")
		if state == "Succeeded" || state == "Failed" {
			return nil
		}
		return fmt.Errorf("the Backup %s is %q: %s", b.GetName(), state, msg)
	})
	require.NoError(t, err, "%s: the first scheduled backup", d.Key())
	require.Equal(t, "Succeeded", state, "%s: the scheduled backup %s: %s", d.Key(), b.GetName(), msg)
	instance, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "instanceRef", "name")
	storage, _, _ := unstructured.NestedString(b.Object, "spec", "storageRef", "name")
	class, _, _ := unstructured.NestedString(b.Object, "spec", "classRef", "name")
	assert.Equal(t, d.Name, instance, "%s: the scheduled backup %s is of another Instance", d.Key(), b.GetName())
	assert.Equal(t, d.BackupStorage, storage, "%s: the scheduled backup %s goes to another storage", d.Key(), b.GetName())
	assert.NotEmpty(t, class, "%s: the scheduled backup %s has no class", d.Key(), b.GetName())
	up := d.UpstreamGVK()
	gvk := schema.GroupVersionKind{Group: up.Group, Version: up.Version, Kind: engineBackupKinds[d.Engine]}
	_, err = framework.Get(ctx, cluster.Client, gvk, d.Namespace, b.GetName())
	require.NoError(t, err, "%s: the scheduled backup %s mirrors no %s of the same name", d.Key(), b.GetName(), gvk.Kind)
	t.Logf("%s: the scheduled backup %s succeeded", d.Key(), b.GetName())
}
