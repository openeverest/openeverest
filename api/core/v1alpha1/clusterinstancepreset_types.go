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

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// ClusterInstancePresetSpec defines the desired state of
// ClusterInstancePreset. It is an Instance spec without the fields that only
// make sense on one Instance, like InstancePresetSpec, and without the
// references to namespaced objects, which a cluster-scoped preset cannot
// resolve: userSecretRef, backup.storages and monitoring.destinations.
//
// +kubebuilder:validation:XValidation:rule="!has(self.dataSource)",message="a preset cannot set dataSource: it seeds one Instance from one backup, once"
// +kubebuilder:validation:XValidation:rule="!has(self.lifecycle)",message="a preset cannot set lifecycle: an Instance is created running"
// +kubebuilder:validation:XValidation:rule="!has(self.maintenance) || !has(self.maintenance.approved)",message="a preset cannot set maintenance.approved: it approves one action of one Instance"
// +kubebuilder:validation:XValidation:rule="!has(self.userSecretRef)",message="a ClusterInstancePreset cannot set userSecretRef: it names a Secret in the Instance's namespace"
// +kubebuilder:validation:XValidation:rule="!has(self.backup) || !has(self.backup.storages)",message="a ClusterInstancePreset cannot set backup.storages: they name BackupStorages in the Instance's namespace"
// +kubebuilder:validation:XValidation:rule="!has(self.monitoring) || !has(self.monitoring.destinations)",message="a ClusterInstancePreset cannot set monitoring.destinations: they name MonitoringDestinations in the Instance's namespace"
type ClusterInstancePresetSpec struct {
	InstanceSpec `json:",inline"`
}

// ClusterInstancePresetStatus defines the observed state of ClusterInstancePreset.
type ClusterInstancePresetStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=cpre;cpreset,categories=openeverest
// +kubebuilder:printcolumn:name="Provider",type="string",JSONPath=".spec.providerRef.name"
// +kubebuilder:printcolumn:name="Topology",type="string",JSONPath=".spec.topology.type"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// ClusterInstancePreset is a cluster-scoped template of provider-specific
// defaults for creating Instances.
//
// It is similar to an InstancePreset. But it is cluster-scoped and it is
// used to create Instances in any namespace. Therefore it must not embed
// any namespace-scoped reference.
type ClusterInstancePreset struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of ClusterInstancePreset
	// +required
	Spec ClusterInstancePresetSpec `json:"spec"`

	// status defines the observed state of ClusterInstancePreset
	// +optional
	Status ClusterInstancePresetStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ClusterInstancePresetList contains a list of ClusterInstancePreset.
type ClusterInstancePresetList struct {
	metav1.TypeMeta `json:",inline"`

	metav1.ListMeta `json:"metadata,omitzero"`

	Items []ClusterInstancePreset `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(ClusterInstancePreset), new(ClusterInstancePresetList))
}
