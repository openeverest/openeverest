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

package controller

import (
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/backupclass"
)

// ResolvedVolumeSnapshot is the Instance's spec.backup.volumeSnapshot judged
// against its BackupClass.
type ResolvedVolumeSnapshot struct {
	// Entry is spec.backup.volumeSnapshot.
	Entry *oecorev1.InstanceBackupVolumeSnapshot
	// Reason and Message say why the configuration must not be rendered as
	// specified; both are empty when it must.
	Reason  string
	Message string
}

// Apply reports whether the provider MUST render the volume snapshot
// configuration. When false, the provider MUST keep whatever the live engine
// CR carries for it (hold rule), so snapshot schedules continue against the
// last configuration that worked, and MUST NOT render one the engine does
// not have yet.
func (r *ResolvedVolumeSnapshot) Apply() bool {
	return r.Reason == ""
}

// BackupVolumeSnapshot judges the Instance's spec.backup.volumeSnapshot
// against its BackupClass. It returns nil when the Instance sets none. The
// configuration may be rendered only when the class takes volume snapshots
// and supports every option the Instance sets; a configuration the provider
// rejected with RejectVolumeSnapshot keeps that verdict.
func (c *Context) BackupVolumeSnapshot() (*ResolvedVolumeSnapshot, error) {
	if c.volumeSnapshotResolved {
		return c.volumeSnapshot, nil
	}
	spec := c.in.Spec.Backup
	if spec == nil || spec.VolumeSnapshot == nil {
		c.volumeSnapshotResolved = true
		return nil, nil //nolint:nilnil // the Instance sets no volume snapshot configuration
	}
	class, err := c.BackupClassForInstance()
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	rv := &ResolvedVolumeSnapshot{Entry: spec.VolumeSnapshot}
	rv.Reason, rv.Message = backupclass.VolumeSnapshotIssue(c.in, class)
	if r := c.volumeSnapshotRejection; r != nil && rv.Apply() {
		rv.Reason, rv.Message = r.reason, r.message
	}
	c.volumeSnapshot, c.volumeSnapshotResolved = rv, true
	return rv, nil
}

// RejectVolumeSnapshot records that the provider cannot render the
// Instance's spec.backup.volumeSnapshot, because of err, for example a
// VolumeSnapshotClass that does not exist. It is reported on
// BackupConfigured and in status.backup.volumeSnapshot as
// VolumeSnapshotRejected, and the provider applies the hold rule to it as
// for any configuration that is not Apply.
func (c *Context) RejectVolumeSnapshot(err error) {
	r := &backupStorageRejection{
		reason:  oecorev1.ReasonVolumeSnapshotRejected,
		message: fmt.Sprintf("volume snapshot: %v", err),
	}
	c.volumeSnapshotRejection = r
	if c.volumeSnapshot != nil && c.volumeSnapshot.Apply() {
		c.volumeSnapshot.Reason, c.volumeSnapshot.Message = r.reason, r.message
	}
}
