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

// Condition types for MonitoringDestination. Each type has exactly one writer.
const (
	// MonitoringDestinationConditionAccepted is owned by core: class found,
	// parameters valid against the class schema, credential keys present.
	MonitoringDestinationConditionAccepted = "Accepted"
	// MonitoringDestinationConditionReady is owned by the class controller:
	// the backend is reachable, the credentials are valid and the server
	// version is supported.
	MonitoringDestinationConditionReady = "Ready"
)

// InUseProtectionFinalizer is held by core on every MonitoringDestination
// and removed only once it is being deleted and no Instance lists it any
// more, Instances being deleted included, read uncached so an Instance the
// cache has not seen yet still holds the deletion. The primary guard is the
// admission policy that refuses the deletion while status.attachedInstances
// is above zero; the finalizer covers a count that is not up to date yet
// and Instances being deleted, which the count leaves out until the
// destination's own deletion starts. Core replaces
// contract.LegacyMonitoringDestinationFinalizer, its name before the rename,
// with it.
const InUseProtectionFinalizer = "monitoring.openeverest.io/monitoringdestination-protection"

// Selectable fields of MonitoringDestination, the keys a field selector
// lists destinations by (kubectl get --field-selector, the HTTP API's
// ?class= and ?secret=). They match the selectablefield markers below.
const (
	// DestinationClassField is the referenced MonitoringClass name.
	DestinationClassField = "spec.classRef.name"
	// DestinationCredentialsSecretField is the credentials Secret name.
	DestinationCredentialsSecretField = "spec.authentication.credentialsSecretRef.name"
	// DestinationCASecretField is the name of the Secret holding the CA
	// bundle.
	DestinationCASecretField = "spec.tls.ca.secretKeyRef.name" //nolint:gosec // a field path, not a credential
)

// Reasons for the MonitoringDestination Accepted condition, besides
// ReasonAccepted, ReasonClassNotFound, ReasonInvalidParameters and
// ReasonAuthModeUnsupported.
const (
	ReasonCredentialsNotFound = "CredentialsNotFound"
	ReasonInvalidCABundle     = "InvalidCABundle"
)

// ReadyReason is a reason of the MonitoringDestination Ready condition. The
// condition status is derived from the reason, see Status.
type ReadyReason string

// Reasons for the MonitoringDestination Ready condition.
const (
	// ReasonReady means the backend is reachable, the credentials are valid
	// and the server version is supported.
	ReasonReady ReadyReason = "Ready"
	// ReasonReadyPending means the controller has not probed the backend
	// yet; it is the CRD default.
	ReasonReadyPending ReadyReason = "Pending"
	// ReasonUnreachable means the backend could not be reached.
	ReasonUnreachable ReadyReason = "Unreachable"
	// ReasonUnauthorized means the backend rejected the credentials.
	ReasonUnauthorized ReadyReason = "Unauthorized"
	// ReasonUnsupportedServerVersion means the backend version is not
	// supported.
	ReasonUnsupportedServerVersion ReadyReason = "UnsupportedServerVersion"
	// ReasonReadyInvalidParameters means the controller could not decode the
	// destination parameters.
	ReasonReadyInvalidParameters ReadyReason = "InvalidParameters"
)

// Status returns the condition status the reason implies; unknown reasons
// imply False.
func (r ReadyReason) Status() metav1.ConditionStatus {
	switch r {
	case ReasonReady:
		return metav1.ConditionTrue
	case ReasonReadyPending:
		return metav1.ConditionUnknown
	case ReasonUnreachable, ReasonUnauthorized, ReasonUnsupportedServerVersion, ReasonReadyInvalidParameters:
		return metav1.ConditionFalse
	default:
		return metav1.ConditionFalse
	}
}

// MonitoringDestinationSpec defines the desired state of MonitoringDestination.
type MonitoringDestinationSpec struct {
	// ClassRef references the cluster-scoped MonitoringClass this destination
	// belongs to. Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.classRef is immutable"
	ClassRef common.ObjectRef `json:"classRef"`
	// Authentication names one of the class's authModes and, for every mode
	// but WorkloadIdentity and Anonymous, the Secret in the same namespace
	// holding that mode's credentials keys. Defaults to mode Anonymous, which
	// only classes that list Anonymous accept.
	// +kubebuilder:default={mode: "Anonymous"}
	// +optional
	Authentication common.Authentication `json:"authentication,omitzero"`
	// TLS is how the backend's certificate is verified.
	// +optional
	TLS *common.TLSConfig `json:"tls,omitempty"`
	// Parameters are validated against
	// MonitoringClass.spec.destinationParametersSchema.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// SecretNames returns the names of the Secrets the destination references.
func (s *MonitoringDestinationSpec) SecretNames() []string {
	var names []string
	if ref := s.Authentication.CredentialsSecretRef; ref != nil {
		names = append(names, ref.Name)
	}
	if s.TLS != nil && s.TLS.CA != nil && s.TLS.CA.SecretKeyRef != nil && !slices.Contains(names, s.TLS.CA.SecretKeyRef.Name) {
		names = append(names, s.TLS.CA.SecretKeyRef.Name)
	}
	return names
}

// MonitoringDestinationStatus defines the observed state of
// MonitoringDestination.
type MonitoringDestinationStatus struct {
	// ServerVersion is the backend server version probed by the class
	// controller.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	ServerVersion string `json:"serverVersion,omitempty"`
	// AttachedInstances is the number of Instances in this namespace whose
	// spec.monitoring.destinations lists this destination, whatever the
	// state of their binding. While the destination is not being deleted,
	// Instances being deleted are left out, so an Instance and then its
	// destination can be deleted right away; once the destination is being
	// deleted, they count too, and the number is what its deletion waits
	// for. Written by core; deleting the destination is refused while it is
	// above zero.
	// +kubebuilder:validation:Minimum=0
	// +optional
	AttachedInstances int32 `json:"attachedInstances,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mdest,categories=openeverest
// +kubebuilder:printcolumn:name="Class",type="string",JSONPath=".spec.classRef.name"
// +kubebuilder:printcolumn:name="Auth",type="string",JSONPath=".spec.authentication.mode"
// +kubebuilder:printcolumn:name="Accepted",type="string",JSONPath=".status.conditions[?(@.type==\"Accepted\")].reason"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].reason"
// +kubebuilder:printcolumn:name="Version",type="string",JSONPath=".status.serverVersion"
// +kubebuilder:printcolumn:name="Instances",type="integer",JSONPath=".status.attachedInstances"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Credentials",type="string",JSONPath=".spec.authentication.credentialsSecretRef.name",priority=1
// +kubebuilder:printcolumn:name="CA",type="string",JSONPath=".spec.tls.ca.secretKeyRef.name",priority=1
// +kubebuilder:selectablefield:JSONPath=".spec.classRef.name"
// +kubebuilder:selectablefield:JSONPath=".spec.authentication.credentialsSecretRef.name"
// +kubebuilder:selectablefield:JSONPath=".spec.tls.ca.secretKeyRef.name"
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63",message="a MonitoringDestination name must be at most 63 characters"

// MonitoringDestination is one place a namespace sends monitoring data to,
// typed by a MonitoringClass. Instances send to it through
// spec.monitoring.destinations[].
type MonitoringDestination struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec MonitoringDestinationSpec `json:"spec"`
	// +optional
	// +kubebuilder:default={conditions: {{type: "Ready", status: "Unknown", reason: "Pending", message: "Waiting for controller", lastTransitionTime: "1970-01-01T00:00:00Z"}}}
	Status MonitoringDestinationStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// MonitoringDestinationList contains a list of MonitoringDestination.
type MonitoringDestinationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []MonitoringDestination `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(MonitoringDestination), new(MonitoringDestinationList))
}
