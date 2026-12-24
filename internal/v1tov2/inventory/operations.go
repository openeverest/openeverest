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

package inventory

import (
	"context"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Operation is a backup, restore or data import of a database: an object
// v1 acts on until it reaches a final state.
type Operation struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Database is the name of the database, in Namespace, the operation is
	// for.
	Database string `json:"database"`
	// State is status.state, "" until v1 starts the operation.
	State string `json:"state"`
	// Deleting is whether the object is being deleted, which v1 finishes.
	Deleting bool `json:"deleting,omitempty"`
}

// Key returns the operation's namespace/name.
func (o *Operation) Key() string {
	return o.Namespace + "/" + o.Name
}

// DatabaseKey returns the namespace/name of the database the operation is
// for.
func (o *Operation) DatabaseKey() string {
	return o.Namespace + "/" + o.Database
}

// inProgress reports whether the operation is being deleted, or is in one
// of the states v1 hasn't finished with.
func (o *Operation) inProgress(states ...string) bool {
	return o.Deleting || slices.Contains(states, o.State)
}

// DatabaseClusterBackup is a v1 DatabaseClusterBackup: a backup of a
// database, taken or being taken.
type DatabaseClusterBackup struct {
	Operation `json:",inline"`

	// BackupStorageName is the BackupStorage the backup is kept in.
	BackupStorageName string `json:"backupStorageName"`
	// Started and Completed are when v1 started and completed the backup,
	// nil when it hasn't said.
	Started   *time.Time `json:"started,omitempty"`
	Completed *time.Time `json:"completed,omitempty"`
}

// Duration returns how long the backup took, 0 when unknown.
func (b *DatabaseClusterBackup) Duration() time.Duration {
	if b.Started == nil || b.Completed == nil || b.Completed.Before(*b.Started) {
		return 0
	}
	return b.Completed.Sub(*b.Started)
}

// InProgress reports whether v1 is still taking or deleting the backup. Its
// states are Starting, Running, Succeeded, Failed and Deleting.
func (b *DatabaseClusterBackup) InProgress() bool {
	return b.inProgress("", "Starting", "Running", "Deleting")
}

// DatabaseClusterRestore is a v1 DatabaseClusterRestore: a restore of a
// backup into a database.
type DatabaseClusterRestore struct {
	Operation `json:",inline"`

	// BackupName is the DatabaseClusterBackup restored, if any.
	BackupName string `json:"backupName,omitempty"`
	// BackupStorageName is the BackupStorage of the backup restored, when
	// the restore names a backup by its path rather than BackupName.
	BackupStorageName string `json:"backupStorageName,omitempty"`
}

// InProgress reports whether v1 is still restoring. Its states are Starting,
// Restoring, Succeeded and Failed; v1 treats any other state as final.
func (r *DatabaseClusterRestore) InProgress() bool {
	return r.inProgress("", "Starting", "Restoring")
}

// DataImportJob is a v1 DataImportJob: an import of data into a database.
type DataImportJob struct {
	Operation `json:",inline"`

	// DataImporterName is the DataImporter that imports the data.
	DataImporterName string `json:"dataImporterName"`
}

// InProgress reports whether v1 is still importing. Its states are Pending,
// Running, Succeeded, Failed and Error, which v1 retries.
func (j *DataImportJob) InProgress() bool {
	return j.inProgress("", "Pending", "Running", "Error")
}

// DatabaseClusterBackupGVK returns the kind of v1's DatabaseClusterBackup.
func DatabaseClusterBackupGVK() schema.GroupVersionKind {
	return everestGVK("DatabaseClusterBackup")
}

// DatabaseClusterRestoreGVK returns the kind of v1's DatabaseClusterRestore.
func DatabaseClusterRestoreGVK() schema.GroupVersionKind {
	return everestGVK("DatabaseClusterRestore")
}

// DataImportJobGVK returns the kind of v1's DataImportJob.
func DataImportJobGVK() schema.GroupVersionKind {
	return everestGVK("DataImportJob")
}

type v1Status struct {
	State string `json:"state"`
}

// v1DatabaseClusterBackup is the part of v1's DatabaseClusterBackup the tool
// reads.
type v1DatabaseClusterBackup struct {
	Spec struct {
		DBClusterName     string `json:"dbClusterName"`
		BackupStorageName string `json:"backupStorageName"`
	} `json:"spec"`
	Status v1BackupStatus `json:"status"`
}

// v1BackupStatus is the status of v1's DatabaseClusterBackup: created is
// when its operator backup started.
type v1BackupStatus struct {
	v1Status

	Created   *metav1.Time `json:"created,omitempty"`
	Completed *metav1.Time `json:"completed,omitempty"`
}

// v1DatabaseClusterRestore is the part of v1's DatabaseClusterRestore the
// tool reads.
type v1DatabaseClusterRestore struct {
	Spec struct {
		DBClusterName string `json:"dbClusterName"`
		DataSource    struct {
			DBClusterBackupName string `json:"dbClusterBackupName"`
			BackupSource        *struct {
				BackupStorageName string `json:"backupStorageName"`
			} `json:"backupSource"`
		} `json:"dataSource"`
	} `json:"spec"`
	Status v1Status `json:"status"`
}

// v1DataImportJob is the part of v1's DataImportJob the tool reads.
type v1DataImportJob struct {
	Spec struct {
		TargetClusterName string `json:"targetClusterName"`
		DataImporterName  string `json:"dataImporterName"`
	} `json:"spec"`
	Status v1Status `json:"status"`
}

func newOperation(u *unstructured.Unstructured, database string, s v1Status) Operation {
	return Operation{
		Namespace: u.GetNamespace(),
		Name:      u.GetName(),
		Database:  database,
		State:     s.State,
		Deleting:  u.GetDeletionTimestamp() != nil,
	}
}

func backups(ctx context.Context, c client.Reader, namespace string) ([]DatabaseClusterBackup, error) {
	return listAs(ctx, c, DatabaseClusterBackupGVK(), namespace, func(u *unstructured.Unstructured, v1 *v1DatabaseClusterBackup) DatabaseClusterBackup {
		b := DatabaseClusterBackup{
			Operation:         newOperation(u, v1.Spec.DBClusterName, v1.Status.v1Status),
			BackupStorageName: v1.Spec.BackupStorageName,
		}
		if c := v1.Status.Created; c != nil {
			started := c.Time.UTC()
			b.Started = &started
		}
		if c := v1.Status.Completed; c != nil {
			completed := c.Time.UTC()
			b.Completed = &completed
		}
		return b
	})
}

func restores(ctx context.Context, c client.Reader, namespace string) ([]DatabaseClusterRestore, error) {
	return listAs(ctx, c, DatabaseClusterRestoreGVK(), namespace, func(u *unstructured.Unstructured, v1 *v1DatabaseClusterRestore) DatabaseClusterRestore {
		r := DatabaseClusterRestore{
			Operation:  newOperation(u, v1.Spec.DBClusterName, v1.Status),
			BackupName: v1.Spec.DataSource.DBClusterBackupName,
		}
		if s := v1.Spec.DataSource.BackupSource; s != nil {
			r.BackupStorageName = s.BackupStorageName
		}
		return r
	})
}

func dataImports(ctx context.Context, c client.Reader, namespace string) ([]DataImportJob, error) {
	return listAs(ctx, c, DataImportJobGVK(), namespace, func(u *unstructured.Unstructured, v1 *v1DataImportJob) DataImportJob {
		return DataImportJob{
			Operation:        newOperation(u, v1.Spec.TargetClusterName, v1.Status),
			DataImporterName: v1.Spec.DataImporterName,
		}
	})
}
