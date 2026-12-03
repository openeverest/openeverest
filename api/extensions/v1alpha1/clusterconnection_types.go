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

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
)

// ClusterConnectionSpec configures a remote OpenEverest agent connection.
type ClusterConnectionSpec struct {
	// Endpoint is the HTTPS URL of the remote OpenEverest agent.
	// +required
	// +kubebuilder:validation:Format=uri
	Endpoint string `json:"endpoint"`

	// CredentialsSecretRef references a Secret in the OpenEverest namespace.
	// The Secret must contain "token" and may contain "ca.crt".
	// +required
	CredentialsSecretRef common.NamespacedObjectRef `json:"credentialsSecretRef"`
}

// ClusterConnectionStatus reports connectivity to the remote agent.
type ClusterConnectionStatus struct {
	// Conditions contains the latest connectivity observations.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=clconn

// ClusterConnection registers a spoke cluster with the OpenEverest hub.
type ClusterConnection struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec ClusterConnectionSpec `json:"spec"`
	// +optional
	Status ClusterConnectionStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ClusterConnectionList contains registered spoke cluster connections.
type ClusterConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []ClusterConnection `json:"items"`
}

//nolint:gochecknoinits // Kubernetes API types register with their group scheme at initialization.
func init() {
	SchemeBuilder.Register(&ClusterConnection{}, &ClusterConnectionList{})
}
