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

package v1alpha1

import (
	"net"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// InstanceSpec defines the desired state of Instance
// +kubebuilder:validation:XValidation:rule="!has(self.dataSource) || (has(self.backup) && self.backup.enabled)",message="spec.dataSource requires spec.backup.enabled=true with at least one storage so the provider can read the source backup"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.dataSource) || (has(self.dataSource) && self.dataSource == oldSelf.dataSource)",message="spec.dataSource is immutable once set"
// +kubebuilder:validation:XValidation:rule="!has(self.dataSource) || self.dataSource.type != 'PointInTime' || has(self.dataSource.pointInTime.source.instanceRef)",message="spec.dataSource.pointInTime.source.instanceRef is required when seeding an Instance: a new Instance has no stream of its own, so there is no target Instance to default to"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.userSecretRef) || (has(self.userSecretRef) && self.userSecretRef == oldSelf.userSecretRef)",message="spec.userSecretRef is immutable once set"
type InstanceSpec struct {
	// ProviderRef references the cluster-scoped Provider that manages this
	// Instance (e.g., "percona-server-mongodb", "postgresql"). An Instance's
	// providerRef cannot be changed: the provider that picked it up owns its
	// finalizer and engine resources, and only that provider cleans them up.
	// +kubebuilder:validation:Required
	ProviderRef common.ObjectRef `json:"providerRef"`

	// Version selects a provider-defined version bundle, resolving compatible
	// versions for all components automatically. Per-component versions set
	// in Components take precedence over the bundle.
	// If omitted and the provider defines a default bundle, that bundle is used.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Version string `json:"version,omitempty"`

	// Topology defines the deployment topology and its configuration.
	// +optional
	Topology *TopologySpec `json:"topology,omitempty"`

	// Parameters contains structured parameters that apply to the Instance
	// as a whole, complementing the topology- and component-scoped
	// parameters. The payload is validated against the referenced Provider's
	// .spec.parametersSchema.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`

	// Components defines the component instances for this cluster.
	// The keys are component names (e.g., "engine", "proxy", "backupAgent").
	// Which components are valid depends on the selected topology. A name
	// becomes a label value and part of object names, so it is at most 63
	// characters, starts with a lowercase letter, ends with a letter or digit,
	// and holds only letters, digits and hyphens.
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="component names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	Components map[string]ComponentSpec `json:"components,omitempty"` //nolint:kubeapilinter // keyed by component name, which providers and labels use as an identifier

	// Backup configures the backup feature for this Instance. When enabled,
	// the provider's reconciler is given the resolved BackupClass and storage
	// list so it can configure the engine accordingly (sidecars, agent
	// configuration, etc.). Required to back up the Instance with its
	// ProviderManaged BackupClass.
	// +optional
	Backup *InstanceBackupSpec `json:"backup,omitempty"`

	// DeletionPolicy controls what happens to Backup and Restore CRs that
	// reference this Instance when the Instance is deleted.
	// Cascade (default) instructs the runtime to delete every Backup and
	// Restore in the Instance's namespace whose .spec.instanceRef matches
	// this Instance before tearing down the engine. Each Backup's own
	// .spec.deletionPolicy then independently controls whether its
	// underlying data in the BackupStorage is purged or retained.
	// Orphan instructs the runtime to leave Backup and Restore CRs in
	// place; they survive the Instance deletion and can later be used to
	// restore into a newly-created Instance.
	//
	// The Instance is held in the Terminating phase until all referenced
	// Backups/Restores have been deleted (Cascade) or until the engine
	// resources have been torn down (both policies).
	//
	// The field is mutable on a live Instance but is frozen once deletion
	// has started: switching policies after .metadata.deletionTimestamp
	// has been set is rejected so the cascade path cannot race with
	// itself.
	// +kubebuilder:default=Cascade
	// +optional
	DeletionPolicy InstanceDeletionPolicy `json:"deletionPolicy,omitempty"`

	// DataSource allows creating a new Instance from an existing
	// Backup CR of another Instance.
	//
	// Only ProviderManaged BackupClasses are supported. The referenced Backup
	// must be in the same namespace, in Succeeded state, and its BackupClass
	// must be executed by the Instance's provider. Instance must
	// also have backup enabled and include a storage entry that matches the
	// storage used by the source Backup so the provider can access the data,
	// unless the source Backup is a volume snapshot.
	// +optional
	DataSource *backupv1alpha1.DataSource `json:"dataSource,omitempty"`

	// Maintenance governs how disruptive actions raised against this
	// Instance (e.g. the convergence step after a provider upgrade) are
	// authorized. It does NOT govern the deliberate engine-version upgrade
	// flow (spec.version / spec.components[].version).
	// +optional
	Maintenance *MaintenanceSpec `json:"maintenance,omitempty"`

	// Lifecycle controls whether the Instance runs. Stopping it keeps its
	// data. It is accepted only when the referenced Provider declares
	// .spec.lifecycle.stop.
	// +optional
	Lifecycle *InstanceLifecycleSpec `json:"lifecycle,omitempty"`

	// UserSecretRef optionally seeds the engine's initial (bootstrap)
	// credentials from a Secret in the same namespace, for providers whose
	// engine supports setting initial credentials at creation time.
	//
	// When omitted, the provider generates credentials automatically. The
	// referenced Secret's required keys are provider-specific and validated
	// by the referenced Provider. The field is immutable once set: initial
	// credentials only apply at engine creation time, so changing it later
	// would have no effect.
	// +optional
	UserSecretRef *common.SecretRef `json:"userSecretRef,omitempty"`

	// Monitoring configures where this Instance sends monitoring data. Core
	// creates one MonitoringBinding per destination; the resolved state is
	// mirrored in status.monitoring.destinations[].
	// +optional
	Monitoring *InstanceMonitoringSpec `json:"monitoring,omitempty"`
}

// InstanceDeletionPolicy controls what happens to Backup and Restore CRs
// referencing an Instance when the Instance is deleted. See
// InstanceSpec.DeletionPolicy for the full semantics.
//
// +kubebuilder:validation:Enum=Cascade;Orphan
type InstanceDeletionPolicy string

const (
	// InstanceDeletionPolicyCascade instructs the runtime to delete every
	// Backup and Restore in the Instance's namespace whose
	// .spec.instanceRef matches this Instance before tearing down the
	// engine. Each Backup's own .spec.deletionPolicy independently
	// controls whether its underlying data in the BackupStorage is purged
	// or retained. This is the default and matches the historical
	// behavior of the platform.
	InstanceDeletionPolicyCascade InstanceDeletionPolicy = "Cascade"

	// InstanceDeletionPolicyOrphan instructs the runtime to leave Backup
	// and Restore CRs in place when the Instance is deleted. They survive
	// the Instance and can be used to restore into a newly-created
	// Instance.
	InstanceDeletionPolicyOrphan InstanceDeletionPolicy = "Orphan"
)

// MaintenanceSeverity classifies a disruptive action by its observable
// database impact — what the application experiences, never the internal
// mechanism that produces it. The levels are ordered: NonDisruptive <
// RollingRestart < Downtime.
//
// +kubebuilder:validation:Enum=NonDisruptive;RollingRestart;Downtime
type MaintenanceSeverity string

const (
	// MaintenanceNonDisruptive means the application observes nothing: no
	// restart, no dropped connections.
	MaintenanceNonDisruptive MaintenanceSeverity = "NonDisruptive"

	// MaintenanceRollingRestart means connections blip and reconnect while
	// nodes restart one at a time; high availability is preserved and there
	// is no outage.
	MaintenanceRollingRestart MaintenanceSeverity = "RollingRestart"

	// MaintenanceDowntime means the service is unavailable for a window;
	// writes pause until the action completes.
	MaintenanceDowntime MaintenanceSeverity = "Downtime"
)

// MaintenanceSpec governs how disruptive actions raised against an Instance
// are authorized. The default (NonDisruptive tolerance, no approval) holds
// every restart-or-worse action until the owner approves it, so a provider
// upgrade can never cause surprise downtime.
type MaintenanceSpec struct {
	// AutoApproveUpTo is the standing disruption tolerance: any action at or
	// below this impact applies automatically, anything above it is held on
	// status.pendingMaintenance. It is cause-agnostic — the tolerance applies
	// whether the action was raised by a provider upgrade or anything else.
	// +kubebuilder:default=NonDisruptive
	// +optional
	AutoApproveUpTo MaintenanceSeverity `json:"autoApproveUpTo,omitempty"`

	// Approved is a one-time authorization for an action above the standing
	// tolerance: set it to the exact approvalToken of the held action from
	// status.pendingMaintenance. It is matched literally, authorizes only
	// that occurrence, and re-arms naturally — a later action carries a
	// different token, so a stale value never authorizes it. It is NOT a
	// provider version.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	Approved string `json:"approved,omitempty"`
}

// InstanceLifecycleRunPolicy is the desired operating state of an Instance.
//
// +kubebuilder:validation:Enum=Running;Stopped
type InstanceLifecycleRunPolicy string

const (
	// InstanceLifecycleRunPolicyRunning asks the provider to run the Instance.
	InstanceLifecycleRunPolicyRunning InstanceLifecycleRunPolicy = "Running"

	// InstanceLifecycleRunPolicyStopped asks the provider to stop the
	// Instance's compute while keeping its data.
	InstanceLifecycleRunPolicyStopped InstanceLifecycleRunPolicy = "Stopped"
)

// InstanceLifecycleSpec controls the lifecycle of an Instance.
type InstanceLifecycleSpec struct {
	// RunPolicy controls whether the Instance is running. Omitted means
	// Running. Stopped asks the provider to stop the Instance through the
	// operator's own mechanism (e.g. spec.pause, hibernation), keeping
	// volumes and data. An Instance cannot be created with runPolicy Stopped.
	//
	// While the Instance is stopped, and on the update that stops it, no
	// other spec field may change except deletionPolicy. A single update may
	// start the Instance and change its spec. Disruptive maintenance is held
	// until the start converges, scheduled backups do not run, and operations
	// that need a running Instance wait until it starts.
	// +optional
	RunPolicy InstanceLifecycleRunPolicy `json:"runPolicy,omitempty"`
}

// PendingMaintenanceAction is one disruptive action currently held awaiting
// approval.
type PendingMaintenanceAction struct {
	// Description is a human-readable summary of the action and its
	// observable impact. It never exposes operator internals.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description"`

	// Severity is the action's observable database impact.
	// +kubebuilder:validation:Required
	Severity MaintenanceSeverity `json:"severity"`

	// ApprovalToken is the occurrence-unique, human-readable token the
	// provider assigned to this held action. Copy it verbatim into
	// spec.maintenance.approved to authorize this specific action.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	ApprovalToken string `json:"approvalToken,omitempty"`
}

// InstanceBackupSpec configures the backup feature on an Instance.
//
// Schedules and PITR are configured per storage (under
// .spec.backup.storages[].schedules and .spec.backup.storages[].pitr) so
// that each storage carries its own backup policy. Volume snapshot backups
// write to no storage: they are configured under .spec.backup.volumeSnapshot
// with their own schedules. Schedule names must be unique across all
// storages and the volume snapshot schedules on the Instance because engines
// use them as global identifiers and they appear on mirrored Backup CRs as
// .spec.scheduleName.
//
// +kubebuilder:validation:XValidation:rule="!has(self.storages) || self.storages.all(s1, self.storages.filter(s2, s2.storageRef.name == s1.storageRef.name).size() == 1)",message="storageRef names must be unique across all storages"
// +kubebuilder:validation:XValidation:rule="!has(self.storages) || self.storages.all(s1, !has(s1.schedules) || s1.schedules.all(sch1, self.storages.filter(s2, has(s2.schedules) && s2.schedules.exists(sch2, sch2.name == sch1.name)).size() <= 1 && s1.schedules.filter(sch2, sch2.name == sch1.name).size() == 1))",message="schedule names must be unique across all storages"
// +kubebuilder:validation:XValidation:rule="!has(self.volumeSnapshot) || !has(self.volumeSnapshot.schedules) || self.volumeSnapshot.schedules.all(sch1, self.volumeSnapshot.schedules.filter(sch2, sch2.name == sch1.name).size() == 1 && (!has(self.storages) || !self.storages.exists(s, has(s.schedules) && s.schedules.exists(sch2, sch2.name == sch1.name))))",message="schedule names must be unique across volumeSnapshot.schedules and all storages"
type InstanceBackupSpec struct {
	// Enabled toggles the backup feature for this Instance. When false the
	// runtime skips ConfigureBackup() and the rest of this struct is ignored.
	Enabled bool `json:"enabled"` //nolint:kubeapilinter // a toggle that can grow no third state
	// ClassRef references the cluster-scoped BackupClass that the provider
	// should use to configure the engine. The class must have
	// ExecutionMode=ProviderManaged and name the Instance's provider in
	// providerManaged.providerRef.
	// +kubebuilder:validation:Required
	ClassRef common.ObjectRef `json:"classRef"`
	// Storages registers BackupStorages on the engine. Each entry references
	// a BackupStorage resource in the same namespace; the BackupStorage name
	// is also the storage key the engine uses and the value that Backup CRs
	// target via .spec.storageRef. Schedules and PITR are configured per
	// storage via the nested .schedules and .pitr fields.
	//
	// The list is atomic: a server-side apply replaces it whole. An entry is
	// keyed by its nested storageRef.name, which a list map key cannot be,
	// so field managers cannot own single entries.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=10
	Storages []InstanceBackupStorage `json:"storages,omitempty"`
	// VolumeSnapshot enables volume snapshot backups, which keep the backup
	// as CSI VolumeSnapshots of the Instance's volumes instead of writing it
	// to a BackupStorage. The BackupClass must support them
	// (spec.volumeSnapshot); otherwise the runtime leaves the engine's
	// snapshot configuration as it was and reports why on BackupConfigured
	// and status.backup.volumeSnapshot.
	// +optional
	VolumeSnapshot *InstanceBackupVolumeSnapshot `json:"volumeSnapshot,omitempty"`
}

// InstanceBackupVolumeSnapshot configures volume snapshot backups on an
// Instance.
type InstanceBackupVolumeSnapshot struct {
	// ClassName is the VolumeSnapshotClass the snapshots are taken with.
	// Empty means the default VolumeSnapshotClass of each volume's CSI
	// driver. Setting it requires a BackupClass whose
	// spec.volumeSnapshot.className is Supported.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	ClassName string `json:"className,omitempty"`
	// Schedules registers recurring volume snapshot backups. Schedule names
	// must be unique across these and the schedules of all storages.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=10
	Schedules []InstanceVolumeSnapshotSchedule `json:"schedules,omitempty"`
}

// InstanceBackupStorage registers a BackupStorage on the Instance and
// carries the backup policy (schedules, PITR) that targets it.
type InstanceBackupStorage struct {
	// StorageRef references a BackupStorage in the same namespace. The
	// BackupStorage name doubles as the storage key on the engine, so it
	// must be unique across all entries.
	// +kubebuilder:validation:Required
	StorageRef common.ObjectRef `json:"storageRef"`
	// Schedules registers recurring backup tasks that write to this storage.
	// Schedules produce Backup CRs (via the provider's mirroring loop) using
	// the operator-native scheduler — the runtime never spawns CronJobs for
	// ProviderManaged BackupClasses. Schedule names must be unique across
	// all storages on the Instance.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=10
	Schedules []InstanceBackupSchedule `json:"schedules,omitempty"`
	// PITR enables and configures point-in-time recovery writing to this
	// storage. Requires the BackupClass to advertise PITR support via
	// .spec.providerManaged. Engines that support only a single PITR stream
	// (e.g. PSMDB, PXC) require at most one storage on the Instance to set
	// .pitr.enabled=true; this is enforced by the provider, not by the
	// core schema (PG legitimately archives WAL to every configured repo).
	// +optional
	PITR *InstanceBackupStoragePITR `json:"pitr,omitempty"`
}

// BackupScheduleRetentionType selects how a schedule's retention is expressed.
//
// +kubebuilder:validation:Enum=Count;Time
type BackupScheduleRetentionType string

const (
	// BackupScheduleRetentionTypeCount keeps the N most recent backups.
	BackupScheduleRetentionTypeCount BackupScheduleRetentionType = "Count"
	// BackupScheduleRetentionTypeTime keeps backups inside a recovery window
	// expressed as Nd/Nw/Nm.
	BackupScheduleRetentionTypeTime BackupScheduleRetentionType = "Time"
)

// BackupScheduleRetention configures how backups produced by a schedule are
// retained. Type selects which field is meaningful:
//   - Count: keep Count recent backups (Count >= 1)
//   - Time:  keep backups within Duration (e.g. "30d", "4w", "2m")
//
// Omit Retention on the schedule to keep all backups.
//
// The rules read an omitted type as Count, its default, as the preset CRDs,
// which carry these rules, do not apply defaults.
//
// +kubebuilder:validation:XValidation:rule="(!has(self.type) || self.type == 'Count') ? has(self.count) : true",message="count is required when retention type is Count"
// +kubebuilder:validation:XValidation:rule="(!has(self.type) || self.type == 'Count') ? !has(self.duration) : true",message="duration is only allowed when retention type is Time"
// +kubebuilder:validation:XValidation:rule="(has(self.type) && self.type == 'Time') ? !has(self.count) : true",message="count is only allowed when retention type is Count"
// +kubebuilder:validation:XValidation:rule="(has(self.type) && self.type == 'Time') ? has(self.duration) : true",message="duration is required when retention type is Time"
type BackupScheduleRetention struct {
	// Type selects count-based or time-based retention. Omitted means
	// Count.
	// +optional
	// +kubebuilder:default=Count
	Type BackupScheduleRetentionType `json:"type,omitempty"`
	// Count is the number of recent backups to keep when Type is Count.
	// Required when Type is Count (minimum 1). Forbidden when Type is Time.
	// Omit Retention on the schedule to keep all backups.
	// +optional
	// +kubebuilder:validation:Minimum=1
	Count *int32 `json:"count,omitempty"`
	// Duration is the recovery window when Type is Time, in the form
	// <positive-integer><unit> where unit is d (days), w (weeks), or m
	// (months) — e.g. "30d", "4w", "2m". Forbidden when Type is Count.
	// +optional
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*[dwm]$`
	// +kubebuilder:validation:MaxLength=16
	Duration string `json:"duration,omitempty"`
}

// InstanceVolumeSnapshotSchedule configures a recurring volume snapshot
// backup task on the engine.
type InstanceVolumeSnapshotSchedule struct {
	// Name uniquely identifies the schedule. Names must be unique across all
	// storages and the volume snapshot schedules of the Instance.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Enabled toggles the schedule. A disabled schedule is removed from
	// the engine without losing its definition on the Instance.
	Enabled bool `json:"enabled"` //nolint:kubeapilinter // a toggle that can grow no third state
	// Cron is a standard 5-field cron expression. The provider may reject
	// expressions the engine does not support.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Cron string `json:"cron"`
	// Retention configures count-based or time-based backup retention for
	// this schedule. Unset keeps all backups.
	// +optional
	Retention *BackupScheduleRetention `json:"retention,omitempty"`
}

// InstanceBackupSchedule configures a recurring backup task on the engine
// for the parent storage. The provider translates each schedule into the
// engine's native scheduler (e.g. PSMDB BackupTaskSpec, PXC
// PXCScheduledBackupSchedule, pgBackRest schedule). Operator-produced
// backups are mirrored back into Backup CRs by the provider, sharing the
// operator backup's name.
type InstanceBackupSchedule struct {
	// Name uniquely identifies the schedule. The provider uses it as the
	// schedule key on the engine and as the value of Backup.spec.scheduleName
	// on mirrored Backup CRs. Names must be unique across all storages and
	// the volume snapshot schedules of the Instance.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Enabled toggles the schedule. A disabled schedule is removed from
	// the engine without losing its definition on the Instance.
	Enabled bool `json:"enabled"` //nolint:kubeapilinter // a toggle that can grow no third state
	// Cron is a standard 5-field cron expression. The provider may reject
	// expressions the engine does not support.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Cron string `json:"cron"`
	// Retention configures count-based or time-based backup retention for
	// this schedule. Unset keeps all backups.
	// +optional
	Retention *BackupScheduleRetention `json:"retention,omitempty"`
	// Parameters is schedule-specific structured configuration validated
	// against the BackupClass's .spec.parametersSchema. When unset the
	// provider falls back to engine defaults. The schema is the same as for
	// Backup.spec.parameters but applied per-schedule rather than
	// per-backup-run.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// InstanceBackupStoragePITR configures point-in-time recovery writing to
// the parent storage.
type InstanceBackupStoragePITR struct {
	// Enabled toggles PITR for this storage.
	Enabled bool `json:"enabled"` //nolint:kubeapilinter // a toggle that can grow no third state
	// Parameters holds provider-specific PITR options, validated against the
	// BackupClass's .spec.providerManaged.pitrParametersSchema.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// TopologySpec defines the deployment topology and its configuration.
type TopologySpec struct {
	// Type is the topology name (e.g., "sharded", "replicaset").
	// The available topologies are defined by the provider.
	// If omitted, the topology recorded in status.topology.type is used, and
	// before one is recorded the Provider's spec.defaultTopology.
	//
	// provider-runtime refuses a change to another topology unless the
	// provider supports it, and no provider supports one yet.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`

	// Parameters contains topology-specific structured parameters, validated
	// against the provider's topologies[].parametersSchema.
	// Examples: shard count for sharded topology, replication factor, etc.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// The rules below keep a component's identity and shape from being
// removed once set: removing replicas: 5 from a manifest in Git would hand
// the value back to the provider's code, which can pick another one and
// scale the component down, and removing storage would drop the volume.
// storage.size needs no rule of its own: it is required inside a
// Persistent storage. A write that changes the component's type may drop
// or change its storage, which can be dead config for the new type (a PXC
// proxy moving from ProxySQL to HAProxy). A storage stored without a size
// and not Ephemeral may be removed: defaults also apply on read, so an
// alpha.2 storage: {} reads back as {type: Persistent}, and could
// otherwise never be fixed. resources and schedulingPolicy are not
// covered. A stored type "", which typed Go clients drop, may be dropped.
// storage.type has no rule here: the provider decides whether it may
// change, and provider-runtime refuses a change by default.
// The preset CRDs, which embed this type, have the transition rules
// stripped by make generate: nothing reconciles from a preset.

// ComponentSpec is one component of an Instance. On an Instance, once
// set, type, replicas and storage may not be removed, and
// storage.storageClass may not be changed or removed; a write that
// changes type may change or remove storage.
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.type) || size(oldSelf.type) == 0 || has(self.type)",fieldPath=".type",reason=FieldValueForbidden,message="may not be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.replicas) || has(self.replicas)",fieldPath=".replicas",reason=FieldValueForbidden,message="may not be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.storage) || has(self.storage) || (has(oldSelf.type) && has(self.type) && self.type != oldSelf.type) || (!has(oldSelf.storage.size) && (!has(oldSelf.storage.type) || oldSelf.storage.type != 'Ephemeral'))",fieldPath=".storage",reason=FieldValueForbidden,message="may not be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.storage) || !has(oldSelf.storage.storageClass) || !has(self.storage) || (has(self.storage.storageClass) && self.storage.storageClass == oldSelf.storage.storageClass) || (has(oldSelf.type) && has(self.type) && self.type != oldSelf.type)",fieldPath=".storage.storageClass",reason=FieldValueForbidden,message="may not be changed or removed once set"
type ComponentSpec struct {
	// Type of the component from the Provider.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`
	// Version of the component from ComponentVersions.
	// +kubebuilder:validation:MaxLength=63
	Version string `json:"version,omitempty"`
	// Image specifies an override for the image to use.
	// When unspecified, it is autmatically set from the ComponentVersions
	// based on the Version specified.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image,omitempty"`

	// Storage is not a corev1.PersistentVolumeClaimSpec: OpenEverest
	// translates it into each operator's API, and those take a size and a
	// class. Embedding the claim spec would expose fields, such as
	// accessModes, selector, dataSource and volumeMode, that nearly every
	// provider would have to refuse, forever.

	// Storage requirements for this component.
	// For stateless components, this is an optional field.
	// +optional
	Storage *Storage `json:"storage,omitempty"`
	// Resources requirements for this component. The group is replaced as
	// a whole. Unset or {}, the component runs without requests or limits.
	// +optional
	// +structType=atomic
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`
	// Replicas specifies the number of replicas for this component.
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
	// SchedulingPolicy controls where this component's pods run: node
	// selection, pod co-location, anti-affinity, tolerations and topology
	// spread. A set policy replaces the provider's default placement as a
	// whole: setting only a nodeSelector drops the default anti-affinity.
	// Unset, the provider's documented default placement applies; {} sets
	// no constraints.
	// +optional
	// +structType=atomic
	SchedulingPolicy *common.SchedulingPolicy `json:"schedulingPolicy,omitempty"`
	// Service defines how this component is exposed.
	// +optional
	Service *Service `json:"service,omitempty"`
	// +kubebuilder:pruning:PreserveUnknownFields
	// Parameters contains component-specific structured parameters, validated
	// against the provider's components[].parametersSchema. Engine
	// configuration file content is carried here as well, under the
	// provider-declared "configuration" property.
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// Service defines how a component is exposed. Its fields carry the names of
// the Kubernetes Service fields they map to.
type Service struct {
	// Type defines how the component is exposed. The provider ultimately
	// decides and validates the service types it supports.
	// +kubebuilder:default:=ClusterIP
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer
	// +optional
	Type corev1.ServiceType `json:"type,omitempty"`
	// Annotations is a map of key-value pairs for annotating the Service.
	// Commonly used to configure cloud provider settings
	// (e.g., AWS ELB annotations, GCP load balancer settings).
	// +optional
	// +kubebuilder:validation:MaxProperties=64
	// +kubebuilder:validation:XValidation:rule="self.all(k, size(k) <= 317 && size(self[k]) <= 4096)",message="annotation keys must be at most 317 characters and values at most 4096"
	Annotations map[string]string `json:"annotations,omitempty"`
	// LoadBalancerSourceRanges lists the IP addresses and CIDR ranges
	// allowed to reach the load balancer. Only applicable when Type is
	// LoadBalancer. Unset, there is no restriction.
	// +optional
	LoadBalancerSourceRanges SourceRanges `json:"loadBalancerSourceRanges,omitempty"`
}

// SourceRanges lists IP addresses and CIDR ranges.
//
// +listType=set
// +kubebuilder:validation:MaxItems=64
// +kubebuilder:validation:items:MaxLength=43
// +kubebuilder:validation:items:XValidation:rule="isCIDR(self) || isIP(self)",message="must be an IP address or a CIDR range"
type SourceRanges []string

// StorageType says how long a component's data lives.
// +kubebuilder:validation:Enum=Persistent;Ephemeral
type StorageType string

const (
	// StorageTypePersistent data outlives the component's pods, on a volume
	// of storage.size.
	StorageTypePersistent StorageType = "Persistent"
	// StorageTypeEphemeral data lives only as long as the pod, for example
	// in an emptyDir or in memory, and is lost when a pod is rescheduled.
	StorageTypeEphemeral StorageType = "Ephemeral"
)

// Storage describes where a component keeps its data. A missing type is
// Persistent, so the size is required unless the type is Ephemeral.
// +kubebuilder:validation:XValidation:rule="!has(self.size) || (type(self.size) == int ? self.size > 0 : !self.size.startsWith('-') && !(self.size in ['0', '+0', '0Gi', '0Mi', '0G', '0M', '0Ki', '0k', '0Ti', '0T']))",fieldPath=".size",message="must be greater than 0"
// +kubebuilder:validation:XValidation:rule="has(self.size) || (has(self.type) && self.type == 'Ephemeral')",fieldPath=".size",reason=FieldValueRequired,message="is required when type is Persistent"
// +kubebuilder:validation:XValidation:rule="!has(self.size) || !has(self.type) || self.type != 'Ephemeral'",fieldPath=".size",reason=FieldValueForbidden,message="may not be set when type is Ephemeral"
// +kubebuilder:validation:XValidation:rule="!has(self.storageClass) || !has(self.type) || self.type != 'Ephemeral'",fieldPath=".storageClass",reason=FieldValueForbidden,message="may not be set when type is Ephemeral"
type Storage struct {
	// Type says how long the component's data lives. Persistent data
	// outlives its pods, on a volume of size. Ephemeral data lives only as
	// long as the pod, for example in an emptyDir or in memory, and is lost
	// when a pod is rescheduled. Ephemeral is accepted only where the
	// provider declares it for the component and topology. A change of
	// type is refused unless the provider supports it: the type the
	// component runs is recorded in status.components[].storage.type.
	// +optional
	// +kubebuilder:default=Persistent
	Type StorageType `json:"type,omitempty"`
	// Size is the capacity the volume is guaranteed, never a cap. It is
	// required and greater than 0 when type is Persistent, as no default
	// suits every workload, and refused when type is Ephemeral.
	// +optional
	Size resource.Quantity `json:"size,omitzero"`
	// StorageClass names the StorageClass of the volume. It is refused when
	// type is Ephemeral.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	StorageClass *string `json:"storageClass,omitempty"`
}

// IsEphemeral reports whether the storage is Ephemeral. A missing type,
// which a typed object that skipped CRD defaulting has, is Persistent.
func (s *Storage) IsEphemeral() bool {
	return s != nil && s.Type == StorageTypeEphemeral
}

// GetComponentsOfType returns the components of the given type, keyed by name.
func (in *Instance) GetComponentsOfType(t string) map[string]ComponentSpec {
	result := make(map[string]ComponentSpec)
	for name, c := range in.Spec.Components {
		if c.Type == t {
			result[name] = c
		}
	}
	return result
}

// StopRequested reports whether spec.lifecycle asks for the Instance to stop.
func (in *Instance) StopRequested() bool {
	return in.Spec.Lifecycle != nil &&
		in.Spec.Lifecycle.RunPolicy == InstanceLifecycleRunPolicyStopped
}

// GetTopologyType returns the topology type, or empty string if not specified.
func (in *Instance) GetTopologyType() string {
	if in.Spec.Topology == nil {
		return ""
	}
	return in.Spec.Topology.Type
}

// GetTopologyParameters returns the topology parameters as runtime.RawExtension.
// Returns nil if no topology or topology parameters are specified.
func (in *Instance) GetTopologyParameters() *runtime.RawExtension {
	if in.Spec.Topology == nil {
		return nil
	}
	return in.Spec.Topology.Parameters
}

// NormalizedSourceRanges returns source ranges with CIDR notation.
// Single IP addresses are converted to CIDR format (/32 for IPv4, /128 for IPv6).
// Returns nil if SourceRanges is empty.
func (sr *SourceRanges) NormalizedSourceRanges() SourceRanges {
	if sr == nil || len(*sr) == 0 {
		return nil
	}

	ret := make([]string, 0, len(*sr))
	ret = append(ret, *sr...)
	for k, v := range ret {
		if _, _, err := net.ParseCIDR(v); err == nil {
			continue
		}

		ip := net.ParseIP(v)
		if ip == nil {
			continue
		}

		if ip.To4() != nil {
			// IPv4 without a subnet. Add /32 subnet by default.
			ret[k] = v + "/32"
		} else {
			// IPv6 without a subnet. Add /128 subnet by default.
			ret[k] = v + "/128"
		}
	}

	return ret
}

// InstanceStatus defines the observed state of Instance.
type InstanceStatus struct {
	// ObservedGeneration is the metadata.generation the provider-runtime last
	// reconciled. Status describes an older spec while it is lower than
	// metadata.generation. It defaults to -1, so an Instance no provider has
	// reconciled reads as in progress, never as current.
	// +optional
	// +kubebuilder:default=-1
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Phase is where the Instance is in its life: Pending until the database
	// is first available, Provisioned afterwards, Terminating once deletion
	// is requested. The CRD sets Pending at creation; only provider-runtime
	// changes it. Read the conditions for everything else.
	// +optional
	// +kubebuilder:default=Pending
	Phase InstancePhase `json:"phase,omitempty"` //nolint:kubeapilinter // display-only summary, never decision-making; conditions carry the state

	// Version is the effective version bundle that is currently applied to this
	// Instance. On the first reconciliation the provider-runtime writes the
	// resolved default bundle name here and uses this value on every subsequent
	// reconciliation when spec.version is empty. This ensures that a Provider
	// upgrade (which may change the default bundle) never silently triggers an
	// unintended database upgrade on existing Instances.
	//
	// GitOps tools (ArgoCD, Flux) exclude status from diff calculations by
	// default, so this field does not cause spurious out-of-sync alerts.
	//
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Version string `json:"version,omitempty"`

	// Topology is the topology this Instance runs. Before the provider is
	// first called, the provider-runtime writes the topology the Instance
	// resolves to here: spec.topology.type, or the Provider's
	// spec.defaultTopology when it is unset. On every later reconciliation
	// it uses this value when spec.topology.type is empty, so a Provider
	// upgrade that changes the default topology never silently changes the
	// topology of an existing Instance. It refuses a spec.topology.type that
	// differs from it, as no provider supports changing the topology of an
	// Instance yet.
	//
	// It is absent when no topology resolves: the Instance sets none and the
	// Provider declares no default.
	//
	// GitOps tools (ArgoCD, Flux) exclude status from diff calculations by
	// default, so this field does not cause spurious out-of-sync alerts.
	//
	// +optional
	Topology *TopologyStatus `json:"topology,omitempty"`

	// ConnectionSecretRef is a reference to the Secret containing connection details.
	// The Secret is auto-generated by the provider-runtime reconciler with the name
	// "{instance-name}-conn" and owned by the Instance (auto-deleted on cleanup).
	//
	// The Secret uses well-known keys inspired by the Service Binding specification:
	//   - "type"     - Database type (e.g., "mongodb", "postgresql")
	//   - "provider" - Provider name (e.g., "percona-server-mongodb")
	//   - "host"     - Hostname or IP address
	//   - "port"     - Port number
	//   - "username" - Database username
	//   - "password" - Database password
	//   - "uri"      - Full connection URI including credentials
	//
	// +optional
	ConnectionSecretRef *common.SecretRef `json:"connectionSecretRef,omitempty"`
	// Components reports how many pods each component has and how many are
	// Ready, and the storage type each component runs.
	//
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	Components []ComponentStatus `json:"components,omitempty"`

	// Backup surfaces backup-related observability data reported by the
	// provider, such as the latest restorable time for PITR-enabled storages.
	// +optional
	Backup *InstanceBackupStatus `json:"backup,omitempty"`

	// PendingMaintenance lists the disruptive actions currently held awaiting
	// approval. It is recomputed on every reconcile from the actions the
	// provider currently requests above the Instance's tolerance, so it can
	// never go stale: an action the provider stops requesting disappears.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	PendingMaintenance []PendingMaintenanceAction `json:"pendingMaintenance,omitempty"`
	// Monitoring is what the Instance exposes to monitoring (sources) and
	// one read-only summary per spec.monitoring.destinations[] entry.
	// Written only by provider-runtime.
	// +optional
	Monitoring *InstanceMonitoringStatus `json:"monitoring,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// TopologyStatus is the topology an Instance runs, mirroring the shape of
// spec.topology.
type TopologyStatus struct {
	// Type is the name of the topology, one of the Provider's
	// spec.topologies.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`
}

// InstanceBackupStatus surfaces backup-related observability data for the
// Instance, mirroring the shape of spec.backup.
type InstanceBackupStatus struct {
	// Storages is the per-storage backup status, keyed by the logical storage
	// name declared in spec.backup.storages.
	// +listType=map
	// +listMapKey=name
	// +optional
	// +kubebuilder:validation:MaxItems=10
	Storages []InstanceBackupStorageStatus `json:"storages,omitempty"`
	// VolumeSnapshot reports the volume snapshot configuration of
	// spec.backup.volumeSnapshot.
	// +optional
	VolumeSnapshot *InstanceBackupVolumeSnapshotStatus `json:"volumeSnapshot,omitempty"`
}

// InstanceBackupVolumeSnapshotStatus reports whether
// spec.backup.volumeSnapshot is configured on the engine.
type InstanceBackupVolumeSnapshotStatus struct {
	// Reason is why the volume snapshot configuration is not applied to the
	// engine as specified, empty when it is. The engine keeps its last
	// configuration meanwhile.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason,omitempty"`
	// Message explains Reason.
	// +optional
	// +kubebuilder:validation:MaxLength=32768
	Message string `json:"message,omitempty"`
}

// InstanceBackupStorageStatus reports the observed backup state of a single
// entry in spec.backup.storages.
type InstanceBackupStorageStatus struct {
	// Name is the BackupStorage name (matches
	// spec.backup.storages[].storageRef.name).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Location is the path in the storage's bucket under which the engine
	// writes this Instance's backups.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Location string `json:"location,omitempty"`
	// Reason is why the entry is not configured on the engine as specified,
	// empty when it is. An entry the engine already had keeps its last
	// configuration meanwhile.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason,omitempty"`
	// Message explains Reason.
	// +optional
	// +kubebuilder:validation:MaxLength=32768
	Message string `json:"message,omitempty"`
	// PITR reports the point-in-time recovery window observed on this storage.
	// Only populated when PITR is enabled for the storage.
	// +optional
	PITR *InstanceBackupStoragePITRStatus `json:"pitr,omitempty"`
}

// InstanceBackupStoragePITRStatus reports the point-in-time recovery window
// observed on a single backup storage.
//
// The window is authoritative and conservative: every point between
// EarliestRestorableTime and LatestRestorableTime is restorable. Providers
// truncate forward and under-report rather than advertising a range that spans
// a known discontinuity.
type InstanceBackupStoragePITRStatus struct {
	// EarliestRestorableTime is the start of the contiguous recovery window.
	// Providers only ever move this forward relative to the oldest successful
	// backup, so the advertised window never spans a known discontinuity.
	// Unset means no restorable window is known.
	// +optional
	EarliestRestorableTime *metav1.Time `json:"earliestRestorableTime,omitempty"`
	// LatestRestorableTime is the end of the contiguous recovery window.
	// +optional
	LatestRestorableTime *metav1.Time `json:"latestRestorableTime,omitempty"`
	// State summarises whether a trustworthy window exists.
	// +optional
	State PITRState `json:"state,omitempty"`
	// Reason is a CamelCase, machine-readable explanation of State.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason,omitempty"`
	// Message is a human-readable explanation of State.
	// +optional
	// +kubebuilder:validation:MaxLength=32768
	Message string `json:"message,omitempty"`
}

// PITRState summarises whether a point-in-time recovery window can be trusted.
//
// The value is deliberately binary: because providers truncate the window at
// any known discontinuity, a published window is always trustworthy, and there
// is no case where one exists but cannot be relied upon.
//
// +kubebuilder:validation:Enum=Available;Unavailable
type PITRState string

const (
	// PITRStateAvailable indicates a contiguous, trustworthy recovery window.
	PITRStateAvailable PITRState = "Available"
	// PITRStateUnavailable indicates no trustworthy window can be reported.
	// Reason distinguishes the causes: no successful backup yet, the stream
	// has not started, a discontinuity with no clean segment after it, or the
	// storage being unreachable.
	PITRStateUnavailable PITRState = "Unavailable"
)

// InstancePhase says where the Instance is in its life, and nothing else.
// Health, availability and what is happening right now are conditions.
//
// Only provider-runtime writes it, and it only moves forward. It can be
// rebuilt from observation: an Instance whose status was lost starts at
// Pending and becomes Provisioned the next time it is Available. Losing it
// changes only wording, so nothing may decide behaviour on it.
//
// +kubebuilder:validation:Enum=Pending;Provisioned;Terminating
type InstancePhase string

const (
	// InstancePhasePending indicates the database has not been available yet.
	InstancePhasePending InstancePhase = "Pending"

	// InstancePhaseProvisioned indicates the database has been brought up at
	// least once. It says nothing about its health now.
	InstancePhaseProvisioned InstancePhase = "Provisioned"

	// InstancePhaseTerminating indicates deletion was requested.
	InstancePhaseTerminating InstancePhase = "Terminating"
)

// Condition types for Instance.
//
// The summary conditions answer the questions every reader has. Available:
// can clients connect? Ready: has it converged, and with what status word?
// Reconciling or Stalled: wait, or act? NeedsAttention: has a problem been
// observed, even if it may still clear? The remaining conditions are checks
// (True is fine, Unknown is in progress, False is a problem), operations
// (True while a long operation runs) and notices (True when a decision is
// wanted and nothing is broken).
const (
	// ConditionAvailable is True while the published endpoint serves the
	// engine's normal requests: for a database, reads and writes of all its
	// data. It is Unknown when nobody can tell, and it is "as of the last
	// observation". A highly available cluster stays Available through a
	// rolling change.
	ConditionAvailable = "Available"

	// ConditionReady is True when the Instance has converged: the spec was
	// applied, every check that gates it is True, no operation a user asked
	// for is running and nothing is held. Its reason is the one status word
	// every client shows (kubectl, everestctl, Argo CD, the UI), and it always
	// names the cause behind whichever of Stalled and Reconciling is True. Its
	// message is one sentence a person can act on.
	ConditionReady = "Ready"

	// ConditionReconciling is True while provider-runtime or the provider is
	// working towards the spec: wait. kstatus reads it as in progress. While
	// Ready is not True, exactly one of Reconciling and Stalled is True.
	ConditionReconciling = "Reconciling"

	// ConditionStalled is True when the Instance will not converge without a
	// person: act. It is set at once only for causes nothing but a person can
	// resolve, such as a rejected spec, and otherwise once a problem or an
	// unnamed wait has outlasted its deadline. kstatus reads it as failed.
	ConditionStalled = "Stalled"

	// ConditionNeedsAttention is True while a problem is observed: a check
	// that gates Ready is False, or Stalled is True. It lets a client warn
	// before Stalled is set, without knowing which checks gate Ready. It
	// carries the cause's reason and message, and its lastTransitionTime is
	// when the problem began.
	ConditionNeedsAttention = "NeedsAttention"

	// ConditionUnattended is written by core, never by a provider. It is
	// present only while nobody is reconciling the Instance's current spec,
	// and removed as soon as a provider catches up: True with reason
	// ProviderNotFound while the Provider named by spec.providerRef does not
	// exist, Unknown with reason NotResponding while the Provider exists but
	// has not reported on the current generation. Clients honour it only
	// while status.observedGeneration is below metadata.generation.
	ConditionUnattended = "Unattended"

	// ConditionReferencesResolved is a check: False while the Provider, the
	// user Secret or another object the Instance names is missing or does not
	// fit. The provider is not called meanwhile.
	ConditionReferencesResolved = "ReferencesResolved"

	// ConditionSynced is a check: False once the provider's Sync or Status
	// call has failed continuously for a minute, True again on the first
	// success. It is False at once with reason ResourceNotControlled when an
	// object the provider applies exists and the Instance does not control it.
	ConditionSynced = "Synced"

	// ConditionEngineHealthy is a check: False while the provider reports a
	// problem with the engine.
	ConditionEngineHealthy = "EngineHealthy"

	// ConditionStopped is True once the provider has stopped the engine as
	// requested. False with reason Stopping or Starting records a lifecycle
	// transition in progress; otherwise False with reason Running.
	ConditionStopped = "Stopped"

	// ConditionRestoring is an operation: True while a restore is running,
	// including the seeding of a new Instance from a backup.
	ConditionRestoring = "Restoring"

	// ConditionConnectionDetailsReady indicates whether the connection
	// details Secret has been populated by the provider. It does not gate
	// Ready: an engine exposed only inside the cluster may publish none.
	ConditionConnectionDetailsReady = "ConnectionDetailsReady"

	// ConditionStorageResizing is an operation: True while a PVC volume
	// expansion is in flight, and False when storage is in a steady state.
	// Monitoring tools can use this to suppress disk I/O alerts during the
	// storage controller's block metadata rewrite.
	ConditionStorageResizing = "StorageResizing"

	// ConditionUpgrading is an operation: True while a version upgrade is in
	// flight, and False when the instance is running its target version.
	// External CI/CD pipelines can use this to block subsequent
	// infrastructure changes until the upgrade completes.
	ConditionUpgrading = "Upgrading"

	// ConditionBackupConfigured is a check that gates Ready: it indicates
	// whether the provider has successfully configured the backup feature on
	// the instance engine. This condition is only set when
	// Backup.Enabled=true; it remains absent otherwise. When False, the
	// reason and message explain the configuration failure (e.g., storage
	// resolution or PITR wiring error).
	ConditionBackupConfigured = "BackupConfigured"

	// ConditionMonitoringConfigured aggregates status.monitoring.destinations[]:
	// False if any entry is not Accepted or Configured=False, else Unknown if
	// any entry is Unknown or has no binding yet, else True. Its message lists
	// "entry: reason" for every non-True entry. Absent when spec.monitoring
	// has no destinations.
	ConditionMonitoringConfigured = "MonitoringConfigured"

	// ConditionMonitoringReady aggregates the Ready condition of
	// status.monitoring.destinations[] the same way MonitoringConfigured
	// aggregates Configured: False if any entry is Ready=False, else Unknown
	// if any is Unknown, else True. It goes False when a destination is not
	// Ready even though every entry is Configured. It never claims data
	// flows and does not affect the Instance's Ready. Absent when
	// spec.monitoring has no destinations.
	ConditionMonitoringReady = "MonitoringReady"

	// ConditionDataSourceReady is a check that gates Ready: it indicates the
	// outcome of seeding an Instance from .spec.dataSource. The condition is
	// set only when the Instance has a DataSource configured. Status=True
	// means the source data has been fully restored into the new Instance,
	// Unknown that seeding is in progress, and False that it cannot proceed
	// or has failed, with the reason.
	// The condition is sticky: once True it remains True for the lifetime of
	// the Instance.
	ConditionDataSourceReady = "DataSourceReady"

	// ConditionComponentVersionDeprecated is a read-only, informational condition
	// that is True while any of the Instance's effective component versions is
	// flagged as deprecated in the installed Provider catalog. The message
	// names the affected versions and, when scheduled, the provider release
	// that removes them, so owners can remediate before that provider upgrade
	// is attempted. It never blocks or mutates anything.
	ConditionComponentVersionDeprecated = "ComponentVersionDeprecated"

	// ConditionSpecOutdated is a notice: True while the provider's current
	// validation rejects a generation that an earlier provider release
	// accepted. A provider release must not reject a stored Instance the
	// previous release accepted, so that generation is still applied and the
	// Instance is not stalled. The message names the errors. A new
	// generation is applied only once it passes validation. The condition
	// is flipped to False once the spec passes, and removed when a new
	// generation is rejected, which Ready then reports.
	ConditionSpecOutdated = "SpecOutdated"

	// ConditionMaintenancePending is True while at least one disruptive
	// action is held awaiting approval (listed in status.pendingMaintenance),
	// and False once nothing is held. The database keeps running while the
	// condition is True — a held action never affects availability.
	ConditionMaintenancePending = "MaintenancePending"

	// ConditionPodsScheduled is a check that gates Ready: False once a pod has
	// waited more than a minute for a node, for example because a required
	// anti-affinity needs more nodes than the cluster has. The message has
	// one line per affected component and quotes the scheduler. Only set when
	// the provider labels its pods.
	ConditionPodsScheduled = "PodsScheduled"

	// ConditionPodsReady is a check that gates Ready. It is Unknown while a
	// pod is merely not Ready yet (reason NotReady), and False while a pod is
	// in a back-off: CrashLoopBackOff, ImagePullBackOff or
	// CreateContainerConfigError. A crash loop is read from the pod's restart
	// history, so the check does not flap between crashes. The message has
	// one line per affected component. Only set when the provider labels its
	// pods.
	ConditionPodsReady = "PodsReady"
)

// Reasons for the Ready condition. The reason is the status word clients show,
// so besides the reasons below it takes the reason of the check that is False
// (CrashLoopBackOff, Unschedulable, ...) or the type of the operation that is
// running (Restoring, Upgrading, StorageResizing). The vocabulary is open:
// clients must show a reason they do not know.
const (
	// ReasonCreating indicates the database is being brought up for the first
	// time and nothing more specific is known.
	ReasonCreating = "Creating"

	// ReasonApplyingChanges indicates a database that has been up before is
	// converging on its spec and no named operation is running.
	ReasonApplyingChanges = "ApplyingChanges"

	// ReasonStopping indicates the Instance is stopping its compute.
	ReasonStopping = "Stopping"

	// ReasonStarting indicates a stopped Instance is starting its compute.
	ReasonStarting = "Starting"

	// ReasonRunning indicates the lifecycle transition has completed.
	ReasonRunning = "Running"

	// ReasonRequested indicates the engine reached the requested stopped
	// state.
	ReasonRequested = "Requested"

	// ReasonDeleting indicates the Instance is being deleted.
	ReasonDeleting = "Deleting"

	// ReasonWaitingForBackups indicates the deletion of the Instance waits
	// for its Backups, and any Restores, to be deleted first.
	ReasonWaitingForBackups = "WaitingForBackups"

	// ReasonWaitingForRestores indicates the deletion of the Instance waits
	// for its Restores to be deleted first.
	ReasonWaitingForRestores = "WaitingForRestores"

	// ReasonReconcileError indicates the provider's Sync or Status call keeps
	// failing.
	ReasonReconcileError = "ReconcileError"

	// ReasonResourceNotControlled indicates the provider's Sync stopped
	// because an object it applies exists and the Instance is not its
	// controller owner, such as a cluster of the same name created outside
	// the Instance. The provider does not take it over; the message names the
	// object. Synced is False with this reason at once.
	ReasonResourceNotControlled = "ResourceNotControlled"

	// ReasonProgressDeadlineExceeded indicates the Instance has been
	// converging for longer than the progress deadline with no named
	// operation running.
	ReasonProgressDeadlineExceeded = "ProgressDeadlineExceeded"

	// ReasonEngineError is the reason of a problem a provider reports without
	// naming it.
	ReasonEngineError = "EngineError"

	// ReasonProviderNotFound indicates the Provider named by
	// spec.providerRef does not exist. The provider is not called.
	ReasonProviderNotFound = "ProviderNotFound"

	// ReasonNotResponding is the reason of Unattended while the Provider
	// exists but has not reported on the Instance's current generation.
	ReasonNotResponding = "NotResponding"

	// ReasonUserSecretNotFound indicates the Secret named by
	// spec.userSecretRef does not exist. The provider is not called, so a new
	// Instance waits instead of being seeded with generated credentials.
	ReasonUserSecretNotFound = "UserSecretNotFound"

	// ReasonValidationFailed indicates the provider rejected the spec. The
	// message carries the provider's error.
	ReasonValidationFailed = "ValidationFailed"

	// ReasonInvalidReference indicates an object the Instance names exists but
	// its contents don't fit the Instance, such as a user Secret missing a key
	// the provider needs. The provider is not called.
	ReasonInvalidReference = "InvalidReference"

	// ReasonTopologyNotRecorded indicates the provider-runtime could not
	// record status.topology because the Instance CRD dropped the field: the
	// CRD is older than the provider's provider-runtime. The provider is not
	// called until the topology is recorded, which takes an OpenEverest
	// upgrade.
	ReasonTopologyNotRecorded = "TopologyNotRecorded"

	// ReasonStorageTypeNotRecorded indicates the provider-runtime could not
	// record status.components[].storage.type because the Instance CRD
	// dropped the field: the CRD is older than the provider's
	// provider-runtime. The provider is not called until the storage types
	// are recorded, which takes an OpenEverest upgrade.
	ReasonStorageTypeNotRecorded = "StorageTypeNotRecorded"
)

// Reasons for the Available condition.
const (
	// ReasonAvailable indicates the endpoint serves requests.
	ReasonAvailable = "Available"

	// ReasonNotAvailable indicates the endpoint does not serve requests and
	// the provider gave no more specific reason.
	ReasonNotAvailable = "NotAvailable"

	// ReasonNotCreated indicates the database has never been available.
	ReasonNotCreated = "NotCreated"

	// ReasonNotReported indicates the provider cannot tell whether clients
	// can connect while the Instance is converging.
	ReasonNotReported = "NotReported"

	// ReasonLoadingData indicates the Instance is being seeded from a backup,
	// so anything written now would be overwritten.
	ReasonLoadingData = "LoadingData"
)

// Reasons shared by the checks and the summary conditions.
const (
	// ReasonResolved indicates every object the Instance names exists and fits.
	ReasonResolved = "Resolved"

	// ReasonSynced indicates the provider's last Sync and Status calls succeeded.
	ReasonSynced = "Synced"

	// ReasonHealthy indicates the provider reports no problem with the engine.
	ReasonHealthy = "Healthy"

	// ReasonNoProblems is the reason of NeedsAttention while it is False: no
	// problem is observed.
	ReasonNoProblems = "NoProblems"

	// ReasonConverged is the reason of Reconciling and Stalled while they are
	// False because the Instance is Ready.
	ReasonConverged = "Converged"

	// ReasonReconciling is the reason of Stalled while it is False because
	// the Instance is still being worked on.
	ReasonReconciling = "Reconciling"

	// ReasonStalled is the reason of Reconciling while it is False because
	// the Instance is stalled.
	ReasonStalled = "Stalled"

	// ReasonSeeding indicates a new Instance is being seeded from a backup.
	ReasonSeeding = "Seeding"

	// ReasonSucceeded indicates an operation finished successfully.
	ReasonSucceeded = "Succeeded"
)

// Reasons for the PodsScheduled condition.
const (
	// ReasonScheduled indicates no pod has waited more than a minute for a node.
	ReasonScheduled = "Scheduled"

	// ReasonUnschedulable indicates a pod fits no node.
	ReasonUnschedulable = "Unschedulable"
)

// Reasons for the PodsReady condition.
const (
	// ReasonReady indicates every pod is Ready.
	ReasonReady = "Ready"

	// ReasonCrashLoopBackOff indicates a container keeps exiting after it starts.
	ReasonCrashLoopBackOff = "CrashLoopBackOff"

	// ReasonImagePullBackOff indicates a container image cannot be pulled.
	ReasonImagePullBackOff = "ImagePullBackOff"

	// ReasonCreateContainerConfigError indicates a container cannot be created,
	// typically because a Secret or ConfigMap it uses is missing.
	ReasonCreateContainerConfigError = "CreateContainerConfigError"

	// ReasonNotReady indicates a pod is not Ready for no reason listed above,
	// for example while it starts.
	ReasonNotReady = "NotReady"
)

// Reasons for the MaintenancePending condition.
const (
	// ReasonAwaitingApproval indicates at least one held action requires the
	// owner to copy its approvalToken into spec.maintenance.approved before
	// it can proceed.
	ReasonAwaitingApproval = "AwaitingApproval"

	// ReasonNoActionsPending indicates no disruptive action is currently
	// held; everything the provider requested was within the Instance's
	// standing tolerance or has been applied.
	ReasonNoActionsPending = "NoActionsPending"

	// ReasonRetriesExhausted indicates an approved disruptive action kept
	// failing and the runtime stopped retrying it so a crash-looping
	// provider cannot repeatedly disrupt the database. Changing
	// spec.maintenance.approved re-arms the retries: set it to the pending
	// action's token (for actions auto-approved by autoApproveUpTo), or
	// clear and re-set it.
	ReasonRetriesExhausted = "RetriesExhausted"

	// ReasonStopped indicates the Instance converged on its requested stopped
	// state. It also indicates disruptive actions are held while it is stopped.
	ReasonStopped = "Stopped"
)

// Reasons for the BackupConfigured condition set by the provider-runtime before
// it calls the provider. Providers set their own reasons through
// BackupConfigError.
const (
	// ReasonBackupClassNotFound indicates the BackupClass named by
	// spec.backup.classRef does not exist.
	ReasonBackupClassNotFound = "BackupClassNotFound"

	// ReasonBackupClassIncompatible indicates the BackupClass named by
	// spec.backup.classRef is Incompatible with the Instance's provider in
	// its status.providers, or has no entry for it there.
	ReasonBackupClassIncompatible = "BackupClassIncompatible"

	// ReasonBackupClassPending indicates the compatibility of the BackupClass
	// named by spec.backup.classRef with the Instance's provider is not
	// published for the class's current generation yet, or is Pending, as
	// while the provider has not claimed the class. The Instance is held
	// until it is Compatible.
	ReasonBackupClassPending = "BackupClassPending"

	// ReasonBackupStorageNotFound indicates a BackupStorage named in
	// spec.backup.storages does not exist in the Instance's namespace.
	ReasonBackupStorageNotFound = "BackupStorageNotFound"

	// ReasonBackupStorageNotAccepted indicates a BackupStorage named in
	// spec.backup.storages is not Accepted by its BackupStorageClass.
	ReasonBackupStorageNotAccepted = "BackupStorageNotAccepted"

	// ReasonBackupStorageIncompatible indicates the Instance's BackupClass
	// cannot write to a BackupStorage named in spec.backup.storages: the
	// storage's verdict for the class in status.backupClasses is
	// Incompatible.
	ReasonBackupStorageIncompatible = "BackupStorageIncompatible"

	// ReasonBackupStorageVerdictPending indicates the verdict of a
	// BackupStorage named in spec.backup.storages for the Instance's
	// BackupClass is Pending, or predates a change of the storage, the class
	// or its BackupStorageClass. The entry is held until core publishes a
	// current verdict.
	ReasonBackupStorageVerdictPending = "BackupStorageVerdictPending"

	// ReasonBackupStorageLocationChanged indicates the path a storage entry
	// renders to differs from the one recorded in status.backup.storages,
	// for example because the BackupStorage was recreated elsewhere.
	ReasonBackupStorageLocationChanged = "BackupStorageLocationChanged"

	// ReasonUnsupportedParameter indicates a BackupStorage sets a parameter
	// the provider does not know or cannot honour.
	ReasonUnsupportedParameter = "UnsupportedParameter"

	// ReasonImplementationUnsupported indicates the engine does not support
	// the implementation a BackupStorage names.
	ReasonImplementationUnsupported = "ImplementationUnsupported"

	// ReasonTLSOptionUnsupported indicates the engine cannot honour the TLS
	// settings of a BackupStorage.
	ReasonTLSOptionUnsupported = "TLSOptionUnsupported"

	// ReasonVolumeSnapshotUnsupported indicates the Instance sets
	// spec.backup.volumeSnapshot and its BackupClass does not support volume
	// snapshots.
	ReasonVolumeSnapshotUnsupported = "VolumeSnapshotUnsupported"

	// ReasonVolumeSnapshotOptionUnsupported indicates
	// spec.backup.volumeSnapshot sets an option its BackupClass does not
	// support, such as className.
	ReasonVolumeSnapshotOptionUnsupported = "VolumeSnapshotOptionUnsupported"

	// ReasonVolumeSnapshotRejected indicates the provider cannot configure
	// spec.backup.volumeSnapshot on the engine.
	ReasonVolumeSnapshotRejected = "VolumeSnapshotRejected"

	// ReasonBackupStoragesUnusable indicates more than one backup target,
	// entries of spec.backup.storages or spec.backup.volumeSnapshot, is not
	// configured; status.backup names each one's reason.
	ReasonBackupStoragesUnusable = "BackupStoragesUnusable"
)

// Reasons for the MonitoringConfigured condition.
const (
	// ReasonMonitoringConfigured indicates every destination is Configured.
	ReasonMonitoringConfigured = "MonitoringConfigured"

	// ReasonMonitoringNotConfigured indicates at least one destination is
	// not Accepted or not Configured.
	ReasonMonitoringNotConfigured = "MonitoringNotConfigured"

	// ReasonMonitoringPending indicates at least one destination has not
	// reported yet.
	ReasonMonitoringPending = "MonitoringPending"

	// ReasonMonitoringIntegrationUnsupported indicates the provider
	// implements no monitoring interface, so no destination can be served.
	ReasonMonitoringIntegrationUnsupported = "MonitoringIntegrationUnsupported"

	// ReasonMonitoringSourcesRejected indicates the API server rejected the
	// monitoring sources the provider computed, typically because the
	// provider's runtime and the installed Instance CRD disagree; the
	// previously published sources, or none, are kept instead.
	ReasonMonitoringSourcesRejected = "MonitoringSourcesRejected"
)

// Reasons for the MonitoringReady condition, besides ReasonMonitoringPending
// and ReasonMonitoringIntegrationUnsupported.
const (
	// ReasonMonitoringReady indicates every destination is Ready.
	ReasonMonitoringReady = "MonitoringReady"

	// ReasonMonitoringNotReady indicates at least one destination is not
	// Ready.
	ReasonMonitoringNotReady = "MonitoringNotReady"
)

// Reasons for the DataSourceReady condition.
const (
	// ReasonDataSourceWaitingForCluster indicates the provider is waiting
	// for the engine cluster to reach a state where a restore can be issued.
	ReasonDataSourceWaitingForCluster = "WaitingForCluster"

	// ReasonDataSourceRestoring indicates a Restore CR has been created and
	// the operator-native restore is in progress.
	ReasonDataSourceRestoring = "Restoring"

	// ReasonDataSourceSucceeded indicates the initial restore completed
	// successfully and the Instance has been seeded from the source backup.
	ReasonDataSourceSucceeded = "Succeeded"

	// ReasonDataSourceFailed indicates the initial restore failed terminally;
	// the Instance will not be seeded automatically and operator intervention
	// is required.
	ReasonDataSourceFailed = "Failed"

	// ReasonDataSourceSourceBackupNotFound indicates the Backup CR referenced
	// by .spec.dataSource.backup.backupRef does not exist in the Instance namespace.
	ReasonDataSourceSourceBackupNotFound = "SourceBackupNotFound"

	// ReasonDataSourceSourceBackupNotSucceeded indicates the source Backup
	// exists but is not in the Succeeded state, so it cannot be restored.
	ReasonDataSourceSourceBackupNotSucceeded = "SourceBackupNotSucceeded"

	// ReasonDataSourceSourceInstanceNotFound indicates the Instance referenced
	// by .spec.dataSource.pointInTime.source.instanceRef does not exist in the
	// Instance namespace.
	ReasonDataSourceSourceInstanceNotFound = "SourceInstanceNotFound"

	// ReasonDataSourcePITRUnsupported indicates the resolved BackupClass does
	// not advertise point-in-time recovery support.
	ReasonDataSourcePITRUnsupported = "PITRUnsupported"

	// ReasonDataSourceStorageMismatch indicates the Instance's
	// .spec.backup.storages does not include an entry matching the storage
	// used by the source Backup, so the provider cannot access the data.
	ReasonDataSourceStorageMismatch = "StorageMismatch"

	// ReasonDataSourceClassUnsupported indicates the source Backup's
	// BackupClass either does not exist or is Incompatible with the target
	// Instance's provider in its status.providers.
	ReasonDataSourceClassUnsupported = "BackupClassUnsupported"

	// ReasonDataSourceClassPending indicates the compatibility of the source
	// Backup's BackupClass with the target Instance's provider is not
	// published for the class's current generation yet, or is Pending.
	ReasonDataSourceClassPending = "BackupClassPending"

	// ReasonDataSourceUserSecretMismatch indicates the restore failed terminally
	// because the credentials in the Secret named by spec.userSecretRef differ
	// from the users stored in the source backup data, so the engine cannot
	// authenticate against the restored data. Like every False
	// DataSourceReady reason, it is also propagated to Ready.
	ReasonDataSourceUserSecretMismatch = "UserSecretMismatch"
)

// Reasons for the ComponentVersionDeprecated condition.
const (
	// ReasonScheduledForRemoval indicates at least one effective component
	// version is deprecated in the installed Provider catalog and is dropped
	// in a future provider release named in the condition message.
	ReasonScheduledForRemoval = "ScheduledForRemoval"

	// ReasonVersionsUnsupported indicates at least one effective component
	// version is no longer supported by the installed Provider catalog at
	// all — past its removal release or absent entirely. Upgrade the
	// database to a supported version.
	ReasonVersionsUnsupported = "VersionsUnsupported"

	// ReasonVersionsSupported indicates every effective component version is
	// fully supported by the installed Provider catalog.
	ReasonVersionsSupported = "VersionsSupported"
)

// Reasons for the SpecOutdated condition.
const (
	// ReasonNoLongerValid indicates the provider's current validation
	// rejects the applied generation, which an earlier release accepted.
	ReasonNoLongerValid = "NoLongerValid"

	// ReasonPassesValidation indicates the spec passes the provider's
	// current validation.
	ReasonPassesValidation = "PassesValidation"
)

// Reasons for the StorageResizing condition.
const (
	// ReasonStorageExpansionTriggered indicates the operator has updated the
	// PVC; waiting for the cloud provider to provision the additional capacity.
	ReasonStorageExpansionTriggered = "ExpansionTriggered"

	// ReasonStorageFileSystemResizePending indicates the cloud disk is already
	// larger, but the Kubelet has not yet expanded the filesystem inside the pod.
	ReasonStorageFileSystemResizePending = "FileSystemResizePending"

	// ReasonStorageResizeCompleted indicates the resize finished successfully
	// and the new capacity is available to the instance.
	ReasonStorageResizeCompleted = "ResizeCompleted"

	// ReasonStorageQuotaExceeded indicates the cloud provider rejected the
	// expansion request due to a storage quota limit.
	ReasonStorageQuotaExceeded = "QuotaExceeded"

	// ReasonStorageResizeFailed indicates the expansion failed (e.g., the
	// storage class does not support online expansion).
	ReasonStorageResizeFailed = "ResizeFailed"
)

// Reasons for the Upgrading condition.
const (
	// ReasonUpgradeMinorVersionRolling indicates a non-disruptive, pod-by-pod
	// restart is in progress (e.g., 15.1 → 15.2). Traffic continues to be
	// served throughout the rollout.
	ReasonUpgradeMinorVersionRolling = "MinorVersionRolling"

	// ReasonUpgradeMajorDataConversion indicates a disruptive logical upgrade
	// is in progress (e.g., Postgres 14 → 15) that may require downtime.
	ReasonUpgradeMajorDataConversion = "MajorDataConversion"

	// ReasonUpgradeAwaitingReplicaSync indicates the primary has been upgraded
	// but the operator is waiting for read-replicas to catch up before
	// completing the rollout.
	ReasonUpgradeAwaitingReplicaSync = "AwaitingReplicaSync"

	// ReasonUpgradeCompleted indicates the instance is successfully running the
	// version specified in spec.
	ReasonUpgradeCompleted = "UpgradeCompleted"

	// ReasonUpgradeFailed indicates the upgrade encountered a fatal error
	// (e.g., a deprecated configuration parameter) and is stuck or rolling back.
	ReasonUpgradeFailed = "UpgradeFailed"
)

// ComponentStatus counts the pods of one component and records the storage
// type it runs.
type ComponentStatus struct {
	// Name is a key of spec.components.
	// +required
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Selector selects the component's pods in the Instance's namespace, in
	// the form kubectl get pods -l accepts.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	Selector string `json:"selector,omitempty"`
	// Replicas is the number of the component's pods that are not terminating.
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
	// ReadyReplicas is the number of those pods that are Ready.
	// +optional
	ReadyReplicas *int32 `json:"readyReplicas,omitempty"`
	// DesiredReplicas is how many pods the component will have once the
	// current generation has converged, as the provider reports it. It
	// describes status.observedGeneration: it is absent until the provider
	// reports for that generation, during deletion, and for providers that
	// don't report it; clients then show readyReplicas over replicas. Zero is
	// a real target, for example a model scaled to zero. A cluster paused
	// outside OpenEverest keeps its target, so it reads 0 of N; one stopped
	// through its spec has a target of zero.
	//
	// It is meant for display. When a component sums several groups, such as
	// the replica sets of every shard, it cannot tell whether each group has
	// a majority.
	// +optional
	// +kubebuilder:validation:Minimum=0
	DesiredReplicas *int32 `json:"desiredReplicas,omitempty"`
	// Type is spec.components[].type as it was when the provider-runtime
	// recorded storage.type. A write that gives the component another type
	// may also change its storage type, so the runtime records both again
	// before it calls the provider. It is absent when no storage type is
	// recorded and when the spec set no type.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`
	// Storage describes the component's storage as it is provisioned. It is
	// absent for components without storage.
	// +optional
	Storage *ComponentStorageStatus `json:"storage,omitempty"`
}

// ComponentStorageStatus describes a component's storage as it is
// provisioned.
type ComponentStorageStatus struct {
	// Type is the storage type the component runs. Before the provider is
	// first handed the component's storage, the provider-runtime writes
	// spec.components[].storage.type here, and it refuses a spec whose
	// storage type differs from it, as no provider supports changing it
	// yet. The record does not bind a write that gives the component
	// another type, which the runtime records again.
	//
	// It is absent for a Persistent storage without a size, which only an
	// Instance stored before the size was required has: such a storage may
	// still take any type, and the runtime records the type once the
	// storage has a size or is Ephemeral.
	// +optional
	Type StorageType `json:"type,omitempty"`
	// Size is the size the component's volumes have, as the provider reports
	// it: the smallest across its pods, since a resize can be partly done.
	// It differs from spec.components[].storage.size while a resize is under
	// way, when the volumes cannot grow to the size asked for, and when the
	// spec has no size. Clients pre-fill a missing size from it and check
	// that a new size does not shrink the volumes against it, not against
	// the spec. It is absent for providers that don't report it.
	// +optional
	Size *resource.Quantity `json:"size,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=in;inst,categories=openeverest
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$')",message="an Instance name must be an RFC 1035 label: at most 63 lowercase letters, digits and hyphens, starting with a letter and ending with a letter or digit"
// +kubebuilder:selectablefield:JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Provider",type="string",JSONPath=".spec.providerRef.name"
// +kubebuilder:printcolumn:name="Version",type="string",JSONPath=".status.version"
// +kubebuilder:printcolumn:name="Available",type="string",JSONPath=".status.conditions[?(@.type==\"Available\")].status"
// +kubebuilder:printcolumn:name="Status",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].reason"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase",priority=1
// +kubebuilder:printcolumn:name="Stalled",type="string",JSONPath=".status.conditions[?(@.type==\"Stalled\")].status",priority=1
// +kubebuilder:printcolumn:name="Topology",type="string",JSONPath=".spec.topology.type",priority=1
// +kubebuilder:printcolumn:name="Message",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].message",priority=1

// Instance is the Schema for the instances API. Its name is an RFC 1035
// label of at most 63 characters, as it names the Instance's Services and is
// the value of the core.openeverest.io/instance label.
type Instance struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	// +kubebuilder:validation:XValidation:rule="self.providerRef == oldSelf.providerRef",message="spec.providerRef is immutable: delete the Instance and create it again with the provider you want"
	Spec InstanceSpec `json:"spec"`
	// +optional
	// +kubebuilder:default={}
	Status InstanceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// InstanceList contains a list of Instance
type InstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Instance `json:"items"`
}

func init() {
	objectTypes = append(objectTypes, new(Instance), new(InstanceList))
}
