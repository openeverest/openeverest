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
)

// InstancePresetSpec defines the desired state of InstancePreset. It is an
// Instance spec without the fields that only make sense on one Instance:
// dataSource, lifecycle and maintenance.approved.
//
// +kubebuilder:validation:XValidation:rule="!has(self.dataSource)",message="a preset cannot set dataSource: it seeds one Instance from one backup, once"
// +kubebuilder:validation:XValidation:rule="!has(self.lifecycle)",message="a preset cannot set lifecycle: an Instance is created running"
// +kubebuilder:validation:XValidation:rule="!has(self.maintenance) || !has(self.maintenance.approved)",message="a preset cannot set maintenance.approved: it approves one action of one Instance"
type InstancePresetSpec struct {
	InstanceSpec `json:",inline"`
}

// InstancePresetStatus defines the observed state of InstancePreset.
type InstancePresetStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=pre;preset,categories=openeverest
// +kubebuilder:printcolumn:name="Provider",type="string",JSONPath=".spec.providerRef.name"
// +kubebuilder:printcolumn:name="Topology",type="string",JSONPath=".spec.topology.type"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:selectablefield:JSONPath=".spec.providerRef.name"

// InstancePreset is a namespace-scoped template for creating Instances
// within a single namespace.
//
// Because an InstancePreset lives in the same namespace as the Instances
// it produces, it may reference namespace-scoped objects (Secrets, etc.)
// directly by name. It is used for capturing a known-good configuration,
// including concrete local references, and reuse it to create Instances
// in that namespace.
//
// It is similar to a ClusterInstancePreset, however it is scoped to a single
// namespace and can therefore only be used to create Instances within that
// same namespace.
type InstancePreset struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of InstancePreset
	// +required
	Spec InstancePresetSpec `json:"spec"`

	// status defines the observed state of InstancePreset
	// +optional
	Status InstancePresetStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// InstancePresetList contains a list of InstancePreset
type InstancePresetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []InstancePreset `json:"items"`
}

func init() {
	objectTypes = append(objectTypes, new(InstancePreset), new(InstancePresetList))
}
