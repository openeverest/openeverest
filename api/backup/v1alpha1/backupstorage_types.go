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
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// BackupStorageSpec defines the desired state of a BackupStorage: an object
// store, of the technology a BackupStorageClass describes, that backups are
// written to. It is referenced by name from Instance.spec.backup.storages,
// Backup.spec.storageRef, Restore point-in-time sources and BackupImports.
type BackupStorageSpec struct {
	// BackupStorageClassRef names the BackupStorageClass, the object storage
	// technology.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="backupStorageClassRef is immutable"
	BackupStorageClassRef common.ObjectRef `json:"backupStorageClassRef"`
	// Location is where backups are kept. Engines treat it as their catalog,
	// so it cannot change: create a new BackupStorage instead.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="location is immutable"
	Location BackupStorageLocation `json:"location"`
	// Parameters are the connection parameters of the technology, validated
	// against the class's parametersSchema.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
	// Authentication names one of the class's authModes and, for every mode
	// but WorkloadIdentity, the Secret in the same namespace holding that
	// mode's credentials keys.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self.mode != 'Anonymous'",message="a BackupStorage cannot use the Anonymous authentication mode"
	Authentication common.Authentication `json:"authentication"`
	// TLS is how executors verify the server certificate of the store.
	// Absent means the system trust store.
	// +optional
	TLS *common.TLSConfig `json:"tls,omitempty"`
}

// SecretNames returns the names of the Secrets the storage references.
func (s *BackupStorageSpec) SecretNames() []string {
	var names []string
	if ref := s.Authentication.CredentialsSecretRef; ref != nil {
		names = append(names, ref.Name)
	}
	if s.TLS != nil && s.TLS.CA != nil && s.TLS.CA.SecretKeyRef != nil && !slices.Contains(names, s.TLS.CA.SecretKeyRef.Name) {
		names = append(names, s.TLS.CA.SecretKeyRef.Name)
	}
	return names
}

// BackupStorageStatus defines the observed state of a BackupStorage. Core
// writes all of it.
type BackupStorageStatus struct {
	// Conditions: Accepted, and Deleting while a deleted storage waits for
	// its referrers.
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// BackupClasses is whether each Accepted BackupClass can write to the
	// storage. Read an entry through CurrentVerdict, which treats an entry
	// computed from other objects than the current ones as Pending.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	// +optional
	BackupClasses []BackupClassVerdict `json:"backupClasses,omitempty"`
}

// BackupClassVerdict is whether a BackupClass can write to a BackupStorage.
type BackupClassVerdict struct {
	// Name is the BackupClass name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// Compatibility is whether the class can write to the storage.
	// +kubebuilder:validation:Required
	Compatibility common.Compatibility `json:"compatibility"`
	// Reason is why the class cannot write to the storage, or not yet.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Reason string `json:"reason,omitempty"`
	// Message is the human-readable detail of Reason.
	// +kubebuilder:validation:MaxLength=32768
	// +optional
	Message string `json:"message,omitempty"`
	// Observed identifies the objects the verdict was computed from.
	// +kubebuilder:validation:Required
	Observed BackupClassVerdictInputs `json:"observed"`
}

// BackupClassVerdictInputs identify the objects a BackupClassVerdict was
// computed from, so a verdict that predates a change of any of them, or a
// class deleted and recreated under the same name, is recognised as stale.
type BackupClassVerdictInputs struct {
	// StorageGeneration is the generation of the BackupStorage.
	// +kubebuilder:validation:Minimum=0
	// +optional
	StorageGeneration int64 `json:"storageGeneration,omitempty"`
	// ClassUID is the UID of the BackupClass.
	// +optional
	ClassUID types.UID `json:"classUID,omitempty"` //nolint:tagliatelle // UID, as in metadata.uid references
	// ClassGeneration is the generation of the BackupClass.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ClassGeneration int64 `json:"classGeneration,omitempty"`
	// StorageClassUID is the UID of the storage's BackupStorageClass.
	// +optional
	StorageClassUID types.UID `json:"storageClassUID,omitempty"` //nolint:tagliatelle // UID, as in metadata.uid references
	// StorageClassGeneration is the generation of the storage's
	// BackupStorageClass.
	// +kubebuilder:validation:Minimum=0
	// +optional
	StorageClassGeneration int64 `json:"storageClassGeneration,omitempty"`
}

// BackupStorageLocation is where a BackupStorage keeps its backups. Exactly
// one member is set; objectStore is the only member so far.
type BackupStorageLocation struct {
	// ObjectStore is a bucket, and a prefix within it, in an object store.
	// +kubebuilder:validation:Required
	ObjectStore *ObjectStoreLocation `json:"objectStore"`
}

// ObjectStoreLocation is a bucket, and a prefix within it, in an object store.
type ObjectStoreLocation struct {
	// Bucket is the bucket, or the container for technologies that call it
	// so.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^[^/]+$`
	Bucket string `json:"bucket"`
	// Prefix is the path within the bucket under which backups are written,
	// without leading or trailing slash.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^([^/]+(/[^/]+)*)?$`
	// +kubebuilder:validation:XValidation:rule="!self.split('/').exists(s, s == '.' || s == '..')",message="prefix must not contain '.' or '..' segments"
	// +optional
	Prefix string `json:"prefix,omitempty"`
}

// BackupStorage conditions and their reasons.
const (
	// BackupStorageConditionAccepted reports whether the storage is valid for
	// its BackupStorageClass. It does not test that the store is reachable.
	BackupStorageConditionAccepted = "Accepted"

	// ReasonAccepted means the storage is valid for its class.
	ReasonAccepted = "Accepted"
	// ReasonClassNotFound means the referenced BackupStorageClass does not
	// exist.
	ReasonClassNotFound = "ClassNotFound"
	// ReasonInvalidClass means the BackupStorageClass itself breaks a rule
	// every class must follow.
	ReasonInvalidClass = "InvalidClass"
	// ReasonInvalidLocation means spec.location is not a kind of location
	// the technology has, or breaks one of its naming rules.
	ReasonInvalidLocation = "InvalidLocation"
	// ReasonInvalidParameters means spec.parameters is rejected by the class.
	ReasonInvalidParameters = "InvalidParameters"
	// ReasonAuthModeUnsupported means the class has no authentication mode
	// named by spec.authentication.mode.
	ReasonAuthModeUnsupported = "AuthModeUnsupported"
	// ReasonCredentialsNotFound means the credentials Secret, or a key the
	// authentication mode requires, is missing.
	ReasonCredentialsNotFound = "CredentialsNotFound"
	// ReasonInvalidCABundle means the CA bundle named by spec.tls.ca is
	// missing or holds no PEM certificate.
	ReasonInvalidCABundle = "InvalidCABundle"

	// BackupStorageConditionDeleting is True while a deleted storage waits
	// for its referrers to go.
	BackupStorageConditionDeleting = "Deleting"
	// ReasonWaitingForReferrers means Instances, Backups, Restores or
	// BackupImports still reference the storage.
	ReasonWaitingForReferrers = "WaitingForReferrers"

	// ReasonBackupStorageClassUnsupported means a BackupClass does not list
	// the storage's BackupStorageClass.
	ReasonBackupStorageClassUnsupported = "BackupStorageClassUnsupported"
	// ReasonParameterUnsupported means the parameters schema of a
	// BackupClass's entry for the storage's class rejects its parameters.
	ReasonParameterUnsupported = "ParameterUnsupported"
	// ReasonTLSOptionUnsupported means the storage uses a setting of
	// spec.tls the BackupClass does not honour.
	ReasonTLSOptionUnsupported = "TLSOptionUnsupported"
	// ReasonStorageNotAccepted means the storage is not Accepted yet, so no
	// class can be judged against it.
	ReasonStorageNotAccepted = "StorageNotAccepted"
	// ReasonVerdictPending means core has not judged the storage against
	// the class at their current generations yet.
	ReasonVerdictPending = "VerdictPending"
)

// Selectable fields of BackupStorage, the keys a field selector lists
// storages by (kubectl get --field-selector, the HTTP API's
// ?backupStorageClass= and ?secret=). They match the selectablefield markers
// below.
const (
	// BackupStorageClassField is the referenced BackupStorageClass name.
	BackupStorageClassField = "spec.backupStorageClassRef.name"
	// BackupStorageCredentialsSecretField is the credentials Secret name.
	BackupStorageCredentialsSecretField = "spec.authentication.credentialsSecretRef.name"
	// BackupStorageCASecretField is the name of the Secret holding the CA
	// bundle.
	BackupStorageCASecretField = "spec.tls.ca.secretKeyRef.name" //nolint:gosec // a field path, not a credential
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=bstor,categories=openeverest
// +kubebuilder:printcolumn:name="Class",type="string",JSONPath=".spec.backupStorageClassRef.name"
// +kubebuilder:printcolumn:name="Bucket",type="string",JSONPath=".spec.location.objectStore.bucket"
// +kubebuilder:printcolumn:name="Auth",type="string",JSONPath=".spec.authentication.mode"
// +kubebuilder:printcolumn:name="Accepted",type="string",JSONPath=".status.conditions[?(@.type==\"Accepted\")].reason"
// +kubebuilder:printcolumn:name="Credentials",type="string",JSONPath=".spec.authentication.credentialsSecretRef.name",priority=1
// +kubebuilder:printcolumn:name="CA",type="string",JSONPath=".spec.tls.ca.secretKeyRef.name",priority=1
// +kubebuilder:printcolumn:name="Insecure",type="boolean",JSONPath=".spec.tls.insecureSkipVerify",priority=1
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:selectablefield:JSONPath=".spec.backupStorageClassRef.name"
// +kubebuilder:selectablefield:JSONPath=".spec.authentication.credentialsSecretRef.name"
// +kubebuilder:selectablefield:JSONPath=".spec.tls.ca.secretKeyRef.name"
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63",message="a BackupStorage name must be at most 63 characters"

// BackupStorage is the Schema for the backupstorages API. Its name is at
// most 63 characters: an Instance's providers use it as the storage key on
// the engine (for example the PBM and XtraBackup storage names), and a
// label value holds at most 63.
type BackupStorage struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec BackupStorageSpec `json:"spec"`
	// +optional
	Status BackupStorageStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// BackupStorageList contains a list of BackupStorage.
type BackupStorageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []BackupStorage `json:"items"`
}

func init() {
	objectTypes = append(objectTypes, new(BackupStorage), new(BackupStorageList))
}
