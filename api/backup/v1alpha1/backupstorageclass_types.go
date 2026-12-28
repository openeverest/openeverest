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

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// BackupStorageClassSpec describes one object storage technology: how a
// BackupStorage of the technology is reached and how it authenticates.
type BackupStorageClassSpec struct {
	// DisplayName is the human-readable name of the technology.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Description of the technology.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Description string `json:"description,omitempty"`
	// ParametersSchema validates BackupStorage.spec.parameters, the
	// connection parameters of the technology. The bucket and prefix are
	// BackupStorage.spec.location and transport trust is
	// BackupStorage.spec.tls, so neither belongs in it.
	// +optional
	ParametersSchema common.ParametersSchema `json:"parametersSchema,omitempty"`
	// AuthModes lists the authentication modes of the technology, each with
	// the credentials Secret keys it needs.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	AuthModes []common.AuthMode `json:"authModes"`
	// Validations are CEL rules every BackupStorage of the class must
	// satisfy, for constraints parametersSchema cannot express, such as a
	// naming rule on location.objectStore.bucket or a rule across parameters
	// and tls. self is the BackupStorage's spec. A violation sets the
	// storage's Accepted condition to False with the rule's reason,
	// InvalidLocation or InvalidParameters, and its message.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:XValidation:rule="self.all(v, v.reason in ['InvalidLocation', 'InvalidParameters'])",message="the reason of a validation must be InvalidLocation or InvalidParameters"
	// +listType=atomic
	// +optional
	Validations []common.ClassValidation `json:"validations,omitempty"`
	// UISchema holds rendering hints for the forms that create a
	// BackupStorage of the class, grouped by form: "location" for
	// spec.location, "storage" for spec.parameters and "credentials" keyed by
	// authentication mode.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	UISchema *runtime.RawExtension `json:"uiSchema,omitempty"`
}

// FindAuthMode returns the class's authentication mode named name, or nil.
func (s *BackupStorageClassSpec) FindAuthMode(name string) *common.AuthMode {
	i := slices.IndexFunc(s.AuthModes, func(m common.AuthMode) bool { return m.Name == name })
	if i < 0 {
		return nil
	}
	return &s.AuthModes[i]
}

// AuthModeNames returns the names of the class's authentication modes.
func (s *BackupStorageClassSpec) AuthModeNames() []string {
	names := make([]string, 0, len(s.AuthModes))
	for _, m := range s.AuthModes {
		names = append(names, m.Name)
	}
	return names
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=bsc,categories=openeverest
// +kubebuilder:printcolumn:name="Display Name",type="string",JSONPath=".spec.displayName"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63",message="a BackupStorageClass name must be at most 63 characters"

// BackupStorageClass describes an object storage technology that
// BackupStorages reference. It is pure data: the backup classes that can write
// to it declare so in BackupClass.spec.backupStorageClasses. Its name is at
// most 63 characters because a credentials Secret names its class in the
// openeverest.io/backup-storage-class label.
type BackupStorageClass struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec BackupStorageClassSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// BackupStorageClassList contains a list of BackupStorageClass.
type BackupStorageClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []BackupStorageClass `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(BackupStorageClass), new(BackupStorageClassList))
}
