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

package backup

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// schedule is a v1 backup schedule.
func schedule(name string, enabled bool, cron string, retentionCopies int64, storage string) map[string]any {
	s := map[string]any{"name": name, "enabled": enabled, "schedule": cron, "backupStorageName": storage}
	if retentionCopies != 0 {
		s["retentionCopies"] = retentionCopies
	}
	return s
}

// withBackup sets the backup schedules and PITR of a v1 DatabaseCluster.
func withBackup(t *testing.T, dc *unstructured.Unstructured, pitr map[string]any, schedules ...map[string]any) {
	t.Helper()
	list := make([]any, 0, len(schedules))
	for _, s := range schedules {
		list = append(list, s)
	}
	set(t, dc, list, "spec", "backup", "schedules")
	if pitr != nil {
		set(t, dc, pitr, "spec", "backup", "pitr")
	}
}

// v2Storages converts the BackupStorages of testdata, the aws one also as
// s3-a and s3-b.
func v2Storages(t *testing.T) []backupv1alpha1.BackupStorage {
	t.Helper()
	objs := make([]*unstructured.Unstructured, 0, 5)
	for _, f := range []string{"bs-aws.yaml", "bs-minio.yaml", "bs-ceph-insecure.yaml"} {
		objs = append(objs, storageFixture(t, f))
	}
	for _, name := range []string{"s3-a", "s3-b"} {
		u := storageFixture(t, "bs-aws.yaml")
		u.SetName(name)
		objs = append(objs, u)
	}
	r, err := ConvertStorages(objs, nil)
	require.NoError(t, err)
	return r.Storages
}

func count(n int32) *corev1alpha1.BackupScheduleRetention {
	return &corev1alpha1.BackupScheduleRetention{Type: corev1alpha1.BackupScheduleRetentionTypeCount, Count: &n}
}

func pitrOn(params string) *corev1alpha1.InstanceBackupStoragePITR {
	p := &corev1alpha1.InstanceBackupStoragePITR{Enabled: true}
	if params != "" {
		p.Parameters = &runtime.RawExtension{Raw: []byte(params)}
	}
	return p
}

func chainNote(name string) Note {
	return Note{
		Object:  "DatabaseCluster everest/" + name,
		Field:   "spec.backup",
		Message: "v2 writes backups under <prefix>/backups/everest/" + name + "/<instance UID>/<storage>, so the first backup after the upgrade starts a new backup chain; v1's backups stay under " + name + "/<cluster UID>/",
	}
}

func TestConvertInstanceBackup(t *testing.T) {
	t.Parallel()

	const (
		pxc   = "mig-pxc"
		psmdb = "mig-psmdb"
		pg    = "mig-pg"
	)
	testCases := []struct {
		name    string
		fixture string
		mutate  func(t *testing.T, dc *unstructured.Unstructured)
		opts    func(t *testing.T) Options
		want    *corev1alpha1.InstanceBackupSpec
		dropped []Note
		changed []Note
	}{
		{name: "PXC without backups", fixture: "dc-pxc.yaml"},
		{name: "PSMDB without backups", fixture: "dc-psmdb.yaml"},
		{name: "PostgreSQL without backups", fixture: "dc-pg.yaml"},
		{
			name:    "PXC: several schedules on two storages, and PITR",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "s3-b", "uploadIntervalSec": int64(120)},
					schedule("daily", true, "0 1 * * *", 3, "s3-a"),
					schedule("weekly", true, "0 2 * * 0", 0, "s3-b"),
					schedule("hourly", false, "0 * * * *", 5, "s3-a"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-pxc.yaml"), Storages: v2Storages(t)}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pxc"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{
						StorageRef: common.ObjectRef{Name: "s3-a"},
						Schedules: []corev1alpha1.InstanceBackupSchedule{
							{Name: "daily", Enabled: true, Cron: "0 1 * * *", Retention: count(3)},
							{Name: "hourly", Enabled: false, Cron: "0 * * * *", Retention: count(5)},
						},
					},
					{
						StorageRef: common.ObjectRef{Name: "s3-b"},
						Schedules:  []corev1alpha1.InstanceBackupSchedule{{Name: "weekly", Enabled: true, Cron: "0 2 * * 0"}},
						PITR:       pitrOn(`{"timeBetweenUploads":120}`),
					},
				},
			},
			changed: []Note{chainNote(pxc)},
		},
		{
			name:    "PXC: PITR on a storage without schedules, with the default upload interval",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "minio"},
					schedule("daily", true, "0 1 * * *", 7, "aws"),
				)
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pxc"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{StorageRef: common.ObjectRef{Name: "aws"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 1 * * *", Retention: count(7)}}},
					{StorageRef: common.ObjectRef{Name: "minio"}, PITR: pitrOn("")},
				},
			},
			changed: []Note{chainNote(pxc)},
		},
		{
			name:    "PXC: PITR off, as v1's UI leaves it",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": false, "backupStorageName": ""},
					schedule("daily", false, "0 1 * * *", 0, "aws"),
				)
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pxc"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{StorageRef: common.ObjectRef{Name: "aws"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Cron: "0 1 * * *"}}},
				},
			},
			changed: []Note{chainNote(pxc)},
		},
		{
			name:    "PXC: PITR on without a storage, and a schedule without one",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true},
					schedule("old", false, "0 1 * * *", 0, ""),
				)
			},
			dropped: []Note{
				{Object: "DatabaseCluster everest/" + pxc, Field: "spec.backup.schedules[0]", Message: "the schedule old writes to no storage"},
				{Object: "DatabaseCluster everest/" + pxc, Field: "spec.backup.pitr", Message: "point-in-time recovery is on but writes to no storage"},
			},
		},
		{
			name:    "PSMDB: PITR on the schedules' storage, in whole minutes",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "minio", "uploadIntervalSec": int64(150)},
					schedule("daily", true, "0 1 * * *", 2, "minio"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-psmdb.yaml"), Storages: v2Storages(t)}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "percona-backup-mongodb"},
				Storages: []corev1alpha1.InstanceBackupStorage{{
					StorageRef: common.ObjectRef{Name: "minio"},
					Schedules:  []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 1 * * *", Retention: count(2)}},
					PITR:       pitrOn(`{"oplogSpanMin":"2"}`),
				}},
			},
			changed: []Note{
				{Object: "DatabaseCluster everest/" + psmdb, Field: "spec.backup.pitr.uploadIntervalSec", Message: "v1 uploads the oplog every 2 whole minutes for 150 seconds; so does v2"},
				chainNote(psmdb),
			},
		},
		{
			name:    "PSMDB: a provider release without PITR parameters",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "minio", "uploadIntervalSec": int64(600)},
					schedule("daily", true, "0 1 * * *", 0, "minio"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				// Before provider-percona-server-mongodb 0.7.0, the class
				// declared no PITR parameters.
				class := classFixture(t, "backupclass-psmdb.yaml")
				class.Spec.ProviderManaged.PITRParametersSchema = nil
				return Options{Class: class, Storages: v2Storages(t)}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "percona-backup-mongodb"},
				Storages: []corev1alpha1.InstanceBackupStorage{{
					StorageRef: common.ObjectRef{Name: "minio"},
					Schedules:  []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 1 * * *"}},
					PITR:       pitrOn(""),
				}},
			},
			dropped: []Note{{Object: "DatabaseCluster everest/" + psmdb, Field: "spec.backup.pitr.uploadIntervalSec", Message: "the BackupClass percona-backup-mongodb has no PITR parameter oplogSpanMin, so the engine's default applies"}},
			changed: []Note{chainNote(psmdb)},
		},
		{
			name:    "PSMDB: PITR without schedules goes to the storage of the backups",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, map[string]any{"enabled": true, "backupStorageName": "minio"})
				set(t, dc, "aws", "status", "activeStorage")
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "percona-backup-mongodb"},
				Storages: []corev1alpha1.InstanceBackupStorage{{StorageRef: common.ObjectRef{Name: "aws"}, PITR: pitrOn("")}},
			},
			changed: []Note{
				{Object: "DatabaseCluster everest/" + psmdb, Field: "spec.backup.pitr.backupStorageName", Message: "v1 streams the oplog to the cluster's one storage, aws, not to minio; so does v2"},
				chainNote(psmdb),
			},
		},
		{
			name:    "PSMDB: v1 ignores the upload interval without schedules",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, map[string]any{"enabled": true, "backupStorageName": "aws", "uploadIntervalSec": int64(300)})
				set(t, dc, "aws", "status", "activeStorage")
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-psmdb.yaml"), Storages: v2Storages(t)}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "percona-backup-mongodb"},
				Storages: []corev1alpha1.InstanceBackupStorage{{StorageRef: common.ObjectRef{Name: "aws"}, PITR: pitrOn(`{"oplogSpanMin":"5"}`)}},
			},
			changed: []Note{
				{
					Object:  "DatabaseCluster everest/" + psmdb,
					Field:   "spec.backup.pitr.uploadIntervalSec",
					Message: "v1 ignores the upload interval of a cluster without schedules, so PBM's default of 10 minutes applies; v2 applies it: the oplog is uploaded every 5 whole minutes",
				},
				chainNote(psmdb),
			},
		},
		{
			name:    "PostgreSQL: PITR on every storage with an enabled schedule",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "", "uploadIntervalSec": int64(60)},
					schedule("daily", true, "0 1 * * *", 0, "aws"),
					schedule("weekly", true, "0 2 * * 0", 4, "minio"),
					schedule("monthly", false, "0 3 1 * *", 12, "ceph"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-pg.yaml"), Storages: v2Storages(t)}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pg"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{StorageRef: common.ObjectRef{Name: "aws"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 1 * * *"}}, PITR: pitrOn("")},
					{StorageRef: common.ObjectRef{Name: "minio"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "weekly", Enabled: true, Cron: "0 2 * * 0", Retention: count(4)}}, PITR: pitrOn("")},
					{StorageRef: common.ObjectRef{Name: "ceph"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "monthly", Cron: "0 3 1 * *", Retention: count(12)}}},
				},
			},
			dropped: []Note{{Object: "DatabaseCluster everest/" + pg, Field: "spec.backup.pitr.uploadIntervalSec", Message: "v1 doesn't apply it to PostgreSQL, so it isn't carried over"}},
			changed: []Note{
				{Object: "DatabaseCluster everest/" + pg, Field: "spec.backup.pitr", Message: "pgBackRest archives WAL to every storage, so point-in-time recovery is on for each: [aws minio]"},
				chainNote(pg),
			},
		},
		{
			name:    "PostgreSQL: PITR on without an enabled schedule",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, map[string]any{"enabled": true}, schedule("daily", false, "0 1 * * *", 0, "aws"))
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pg"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{StorageRef: common.ObjectRef{Name: "aws"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Cron: "0 1 * * *"}}},
				},
			},
			dropped: []Note{{Object: "DatabaseCluster everest/" + pg, Field: "spec.backup.pitr", Message: "point-in-time recovery is on but no enabled schedule writes WAL to a storage"}},
			changed: []Note{chainNote(pg)},
		},
		{
			name:    "a class name of the caller's",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil, schedule("daily", true, "0 1 * * *", 0, "aws"))
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{ClassName: "pg-custom"}
			},
			want: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "pg-custom"},
				Storages: []corev1alpha1.InstanceBackupStorage{
					{StorageRef: common.ObjectRef{Name: "aws"}, Schedules: []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 1 * * *"}}},
				},
			},
			changed: []Note{chainNote(pg)},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dc := clusterFixture(t, tc.fixture)
			if tc.mutate != nil {
				tc.mutate(t, dc)
			}
			var opts Options
			if tc.opts != nil {
				opts = tc.opts(t)
			}

			r, err := ConvertInstanceBackup(dc, opts)
			require.NoError(t, err)
			assert.Equal(t, tc.want, r.Backup)
			assert.Equal(t, tc.dropped, r.Dropped)
			assert.Equal(t, tc.changed, r.Changed)
		})
	}
}

func TestConvertInstanceBackupErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		fixture string
		mutate  func(t *testing.T, dc *unstructured.Unstructured)
		opts    func(t *testing.T) Options
		err     string
	}{
		{
			name:    "schedule names that aren't unique",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil,
					schedule("daily", true, "0 1 * * *", 0, "s3-a"),
					schedule("daily", true, "0 2 * * *", 0, "s3-b"),
				)
			},
			err: "spec.backup: Invalid value: schedule names must be unique across all storages",
		},
		{
			name:    "a schedule name longer than v2 takes",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil, schedule(strings.Repeat("a", 64), true, "0 1 * * *", 0, "s3-a"))
			},
			err: "spec.backup.storages[0].schedules[0].name: Too long",
		},
		{
			name:    "PSMDB: more storages than the class allows",
			fixture: "dc-psmdb.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil,
					schedule("daily", true, "0 1 * * *", 0, "s3-a"),
					schedule("weekly", true, "0 2 * * 0", 0, "s3-b"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-psmdb.yaml")}
			},
			err: "the database writes to 2 storages; the BackupClass percona-backup-mongodb allows 1",
		},
		{
			name:    "PostgreSQL: two enabled schedules on one storage",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil,
					schedule("daily", true, "0 1 * * *", 0, "aws"),
					schedule("weekly", true, "0 2 * * 0", 0, "aws"),
				)
			},
			err: "the schedules [daily weekly] write full backups to the storage aws; v2 runs one per storage",
		},
		{
			name:    "PostgreSQL: a storage the class can't write to",
			fixture: "dc-pg.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil, schedule("daily", true, "0 1 * * *", 0, "plain"))
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				u := storageFixture(t, "bs-minio.yaml")
				u.SetName("plain")
				set(t, u, "http://minio.minio.svc.cluster.local:9000", "spec", "endpointURL")
				r, err := ConvertStorages([]*unstructured.Unstructured{u}, nil)
				require.NoError(t, err)
				return Options{Class: classFixture(t, "backupclass-pg.yaml"), Storages: r.Storages}
			},
			err: "the BackupStorage plain: ParameterUnsupported: BackupClass \"pg\" does not support the parameters of the storage",
		},
		{
			name:    "a storage that wasn't converted",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc, nil, schedule("daily", true, "0 1 * * *", 0, "gone"))
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Storages: v2Storages(t)}
			},
			err: "the BackupStorage gone isn't among the converted storages",
		},
		{
			name:    "PXC: PITR parameters the class refuses",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				withBackup(t, dc,
					map[string]any{"enabled": true, "backupStorageName": "s3-a", "uploadIntervalSec": int64(0)},
					schedule("daily", true, "0 1 * * *", 0, "s3-a"),
				)
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t, "backupclass-pxc.yaml")}
			},
			err: "the BackupClass pxc refuses the PITR parameters of the storage s3-a: schema validation failed: validation errors: timeBetweenUploads: Must be greater than or equal to 1",
		},
		{
			name:    "a class name that isn't the class's",
			fixture: "dc-pxc.yaml",
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{ClassName: "other", Class: classFixture(t, "backupclass-pxc.yaml")}
			},
			err: `the class name "other" isn't that of the BackupClass given, "pxc"`,
		},
		{
			name:    "an unknown engine",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, "mariadb", "spec", "engine", "type")
			},
			err: `DatabaseCluster everest/mig-pxc: unknown engine "mariadb"`,
		},
		{
			name:    "an unknown engine with a class name",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				set(t, dc, "mariadb", "spec", "engine", "type")
				withBackup(t, dc, nil, schedule("daily", true, "0 1 * * *", 0, "aws"))
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{ClassName: "mariadb"}
			},
			err: `DatabaseCluster everest/mig-pxc: unknown engine "mariadb"`,
		},
		{
			name:    "not a DatabaseCluster",
			fixture: "dc-pxc.yaml",
			mutate: func(t *testing.T, dc *unstructured.Unstructured) {
				t.Helper()
				dc.SetKind("BackupStorage")
			},
			err: "not a v1 DatabaseCluster but everest.percona.com/v1alpha1, Kind=BackupStorage",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dc := clusterFixture(t, tc.fixture)
			if tc.mutate != nil {
				tc.mutate(t, dc)
			}
			var opts Options
			if tc.opts != nil {
				opts = tc.opts(t)
			}

			_, err := ConvertInstanceBackup(dc, opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestDefaultClassName(t *testing.T) {
	t.Parallel()

	for engine, file := range map[inventory.Engine]string{
		inventory.EnginePXC:        "backupclass-pxc.yaml",
		inventory.EnginePSMDB:      "backupclass-psmdb.yaml",
		inventory.EnginePostgreSQL: "backupclass-pg.yaml",
	} {
		assert.Equal(t, classFixture(t, file).Name, DefaultClassName(engine), engine)
	}
	assert.Empty(t, DefaultClassName("mariadb"))
	assert.ElementsMatch(t, inventory.Engines(), []inventory.Engine{inventory.EnginePXC, inventory.EnginePSMDB, inventory.EnginePostgreSQL})
}
