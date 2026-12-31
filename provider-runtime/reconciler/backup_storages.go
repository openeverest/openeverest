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

package reconciler

import (
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func (r *ProviderReconciler) judgeBackupConfiguration(
	c *controller.Context,
	in *oecorev1.Instance,
) ([]controller.ResolvedBackupStorage, *controller.ResolvedVolumeSnapshot, error) {
	storages, err := r.judgedBackupStorages(c, in)
	if err != nil {
		return nil, nil, fmt.Errorf("judging backup storages: %w", err)
	}
	volumeSnapshot, err := r.judgedVolumeSnapshot(c, in)
	if err != nil {
		return nil, nil, fmt.Errorf("judging volume snapshot configuration: %w", err)
	}
	return storages, volumeSnapshot, nil
}

// judgedBackupStorages returns the verdict on every backup storage entry of
// an Instance with backups enabled, including the entries the provider
// rejected during Sync.
func (r *ProviderReconciler) judgedBackupStorages(c *controller.Context, in *oecorev1.Instance) ([]controller.ResolvedBackupStorage, error) {
	if !r.isBackupProvider() || in.Spec.Backup == nil || !in.Spec.Backup.Enabled {
		return nil, nil
	}
	return c.BackupStorages()
}

// judgedVolumeSnapshot returns the verdict on the volume snapshot
// configuration of an Instance with backups enabled, including a rejection
// the provider staged during Sync, or nil when it sets none.
func (r *ProviderReconciler) judgedVolumeSnapshot(c *controller.Context, in *oecorev1.Instance) (*controller.ResolvedVolumeSnapshot, error) {
	if !r.isBackupProvider() || in.Spec.Backup == nil || !in.Spec.Backup.Enabled {
		return nil, nil //nolint:nilnil // no volume snapshot configuration to judge
	}
	return c.BackupVolumeSnapshot()
}

// setBackupConfigured reports BackupConfigured: True when every storage entry
// and the volume snapshot configuration are configured, otherwise False
// naming each one that is not.
func setBackupConfigured(p *pass, storages []controller.ResolvedBackupStorage, vs *controller.ResolvedVolumeSnapshot) {
	type issue struct{ Reason, Message string }
	var failing []issue
	for _, s := range storages {
		if !s.Apply() {
			failing = append(failing, issue{s.Reason, s.Message})
		}
	}
	if vs != nil && !vs.Apply() {
		failing = append(failing, issue{vs.Reason, vs.Message})
	}
	switch len(failing) {
	case 0:
		p.check(oecorev1.ConditionBackupConfigured, metav1.ConditionTrue,
			"Configured", "Backup configuration applied to engine",
		)
	case 1:
		p.check(oecorev1.ConditionBackupConfigured, metav1.ConditionFalse,
			failing[0].Reason, failing[0].Message,
		)
	default:
		messages := make([]string, 0, len(failing))
		for _, s := range failing {
			messages = append(messages, s.Reason+": "+s.Message)
		}
		p.check(oecorev1.ConditionBackupConfigured, metav1.ConditionFalse,
			oecorev1.ReasonBackupStoragesUnusable, strings.Join(messages, "; "),
		)
	}
}

// setBackupStatus writes status.backup.storages: one entry per judged
// storage with its location, reason and message, and the PITR window the
// provider reported for it. An entry that is not configured, or whose
// BackupClass configuration was not applied, keeps its last recorded
// location. It writes status.backup.volumeSnapshot from the judged volume
// snapshot configuration.
func setBackupStatus(
	in *oecorev1.Instance, storages []controller.ResolvedBackupStorage, vs *controller.ResolvedVolumeSnapshot,
	reported []oecorev1.InstanceBackupStorageStatus, backupClassConfigurationUsable bool,
) {
	previous := make(map[string]string)
	if in.Status.Backup != nil {
		for _, s := range in.Status.Backup.Storages {
			previous[s.Name] = s.Location
		}
	}
	pitr := make(map[string]*oecorev1.InstanceBackupStoragePITRStatus, len(reported))
	for _, s := range reported {
		pitr[s.Name] = s.PITR
	}

	out := make([]oecorev1.InstanceBackupStorageStatus, 0, max(len(storages), len(reported)))
	if len(storages) == 0 {
		out = append(out, reported...)
	}
	for _, s := range storages {
		st := oecorev1.InstanceBackupStorageStatus{
			Name:     s.Name(),
			Location: previous[s.Name()],
			Reason:   s.Reason,
			Message:  s.Message,
			PITR:     pitr[s.Name()],
		}
		if backupClassConfigurationUsable && s.Apply() {
			st.Location = s.Path
		}
		out = append(out, st)
	}
	var vsStatus *oecorev1.InstanceBackupVolumeSnapshotStatus
	if vs != nil {
		vsStatus = &oecorev1.InstanceBackupVolumeSnapshotStatus{Reason: vs.Reason, Message: vs.Message}
	}
	if len(out) == 0 && vsStatus == nil {
		in.Status.Backup = nil
		return
	}
	in.Status.Backup = &oecorev1.InstanceBackupStatus{Storages: out, VolumeSnapshot: vsStatus}
}
