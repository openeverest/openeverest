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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// BackupImportSpec defines the desired state of BackupImport.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable"
type BackupImportSpec struct {
	// ClassRef references the cluster-scoped BackupClass that determines how
	// backups in the storage are parsed. The class's executionMode controls
	// how the import is executed. The ProviderManaged classes are reconciled
	// by the provider.
	// +kubebuilder:validation:Required
	ClassRef common.ObjectRef `json:"classRef"`
	// StorageRef references a BackupStorage in the same namespace whose
	// contents are listed and parsed. The reconciler reads the storage and
	// its credentials secret.
	// +kubebuilder:validation:Required
	StorageRef common.ObjectRef `json:"storageRef"`
}

// BackupImportStatus defines the observed state of BackupImport.
type BackupImportStatus struct {
	// DiscoveredCount is the number of restorable backups found in the
	// storage.
	// +optional
	// +kubebuilder:validation:Minimum=0
	DiscoveredCount int32 `json:"discoveredCount"`
	// CreatedCount is the number of Backup CRs created. Backups are deduped on
	// (storageRef, path), so the import does not create duplicates.
	// +optional
	// +kubebuilder:validation:Minimum=0
	CreatedCount int32 `json:"createdCount"`
	// ObservedGeneration is the .metadata.generation of the BackupImport the state
	// and message were last computed for.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// State is the current state of the backup import.
	// +optional
	State BackupImportState `json:"state,omitempty"`
	// Message is a human-readable message about the current state.
	// +optional
	// +kubebuilder:validation:MaxLength=32768
	Message string `json:"message,omitempty"`
	// Conditions is reserved for conditions in the standard
	// metav1.Condition shape. Nothing sets one yet: State is the primary
	// status of the operation, and conditions will be added alongside it.
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// BackupImportState is a type representing the state of a backup import request.
//
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed;Error
type BackupImportState string

const (
	// BackupImportStatePending indicates the import waits for its backup class
	// or backup storage to exist; Status.Message names the missing object.
	BackupImportStatePending BackupImportState = "Pending"
	// BackupImportStateRunning indicates the executor is discovering the
	// backups in the storage.
	BackupImportStateRunning BackupImportState = "Running"
	// BackupImportStateSucceeded indicates the import completed and the
	// corresponding Backup CRs have been created.
	BackupImportStateSucceeded BackupImportState = "Succeeded"
	// BackupImportStateFailed indicates the import failed terminally; see
	// Status.Message and Status.Conditions.
	BackupImportStateFailed BackupImportState = "Failed"
	// BackupImportStateError indicates a transient error; the controller may retry.
	BackupImportStateError BackupImportState = "Error"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=bimp,categories=openeverest
// +kubebuilder:printcolumn:name="Class",type="string",JSONPath=".spec.classRef.name"
// +kubebuilder:printcolumn:name="Storage",type="string",JSONPath=".spec.storageRef.name"
// +kubebuilder:printcolumn:name="State",type="string",JSONPath=".status.state"
// +kubebuilder:printcolumn:name="Created",type="integer",JSONPath=".status.createdCount"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// BackupImport is the Schema for the backupimports API.
type BackupImport struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of BackupImport
	// +required
	Spec BackupImportSpec `json:"spec"`

	// status defines the observed state of BackupImport
	// +optional
	Status BackupImportStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// BackupImportList contains a list of BackupImport.
type BackupImportList struct {
	metav1.TypeMeta `json:",inline"`

	metav1.ListMeta `json:"metadata,omitzero"`

	Items []BackupImport `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(BackupImport), new(BackupImportList))
}
