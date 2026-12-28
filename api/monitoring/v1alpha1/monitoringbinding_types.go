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
	"k8s.io/apimachinery/pkg/runtime"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// Labels set by core on every MonitoringBinding so executors can watch by
// class and find bindings without parsing names.
const (
	// BindingInstanceLabel is the Instance name; provider-runtime puts the
	// same key on the Instance's pods.
	BindingInstanceLabel = "core.openeverest.io/instance"
	// BindingEntryLabel is the Instance.spec.monitoring.destinations[] entry name.
	BindingEntryLabel = "monitoring.openeverest.io/entry"
	// BindingDestinationLabel is the MonitoringDestination name.
	BindingDestinationLabel = "monitoring.openeverest.io/destination"
	// BindingClassLabel is the resolved MonitoringClass name.
	BindingClassLabel = "monitoring.openeverest.io/class"
)

// Condition types for MonitoringBinding. Each type has exactly one writer.
const (
	// MonitoringBindingConditionAccepted is owned by core: destination,
	// class and provider resolved, class claimed, parameters valid.
	MonitoringBindingConditionAccepted = "Accepted"
	// MonitoringBindingConditionConfigured is owned by the executor named by
	// spec.executionMode (provider-runtime or the class controller). It means
	// configuration was handed to the agent path; it never claims data flows.
	MonitoringBindingConditionConfigured = "Configured"
	// MonitoringBindingConditionReady is owned by core and summarises the
	// binding: True when it is Accepted and Configured and its destination
	// is Ready. It quotes the destination's Ready reason, never its message.
	// Like Configured, it never claims data flows.
	MonitoringBindingConditionReady = "Ready"
)

// BindingReadyReason is a reason of the MonitoringBinding Ready condition.
// The condition status is derived from the reason, see Status.
type BindingReadyReason string

// Reasons for the MonitoringBinding Ready condition.
const (
	// ReasonBindingReady means the binding is Accepted and Configured and
	// its destination is Ready.
	ReasonBindingReady BindingReadyReason = "Ready"
	// ReasonBindingReadyPending means an input has not been reported yet,
	// or was reported for an older generation.
	ReasonBindingReadyPending BindingReadyReason = "Pending"
	// ReasonBindingNotAccepted means the binding is not Accepted.
	ReasonBindingNotAccepted BindingReadyReason = "NotAccepted"
	// ReasonBindingNotConfigured means the binding is not Configured.
	ReasonBindingNotConfigured BindingReadyReason = "NotConfigured"
	// ReasonDestinationNotReady means the destination is not Ready.
	ReasonDestinationNotReady BindingReadyReason = "DestinationNotReady"
)

// Status returns the condition status the reason implies; unknown reasons
// imply False.
func (r BindingReadyReason) Status() metav1.ConditionStatus {
	switch r {
	case ReasonBindingReady:
		return metav1.ConditionTrue
	case ReasonBindingReadyPending:
		return metav1.ConditionUnknown
	case ReasonBindingNotAccepted, ReasonBindingNotConfigured, ReasonDestinationNotReady:
		return metav1.ConditionFalse
	default:
		return metav1.ConditionFalse
	}
}

// Reasons for the Accepted condition.
const (
	ReasonAccepted               = "Accepted"
	ReasonDestinationNotFound    = "DestinationNotFound"
	ReasonDestinationTerminating = "DestinationTerminating"
	ReasonClassNotFound          = "ClassNotFound"
	ReasonClassNotAccepted       = "ClassNotAccepted"
	ReasonProviderNotFound       = "ProviderNotFound"
	ReasonIntegrationUnsupported = "IntegrationUnsupported"
	ReasonIntegrationInUse       = "IntegrationInUse"
	ReasonIncompatible           = "Incompatible"
	ReasonInvalidParameters      = "InvalidParameters"
	ReasonAuthModeUnsupported    = "AuthModeUnsupported"
	// ReasonKindUnsupported means the class lists requires.kinds and no
	// component's kind is among them.
	ReasonKindUnsupported = "KindUnsupported"
	// ReasonPodMetadataUnsupported means the class requests pod metadata
	// and no component meeting its other requirements declares
	// podMetadata: Supported.
	ReasonPodMetadataUnsupported = "PodMetadataUnsupported"
)

// ConfiguredReason is a reason of the Configured condition. The condition
// status is derived from the reason, see Status.
type ConfiguredReason string

// Reasons for the Configured condition.
const (
	// ReasonConfigured means the configuration was handed to the agent path.
	ReasonConfigured ConfiguredReason = "Configured"
	// ReasonAgentTLSNotVerified means the configuration was handed to an
	// agent that does not verify the destination's certificate, whatever
	// spec.tls says.
	ReasonAgentTLSNotVerified ConfiguredReason = "AgentTLSNotVerified"
	// ReasonMaintenancePending means newer content awaits the owner's
	// approval while the live content is kept.
	ReasonMaintenancePending ConfiguredReason = "MaintenancePending"
	// ReasonPending means the executor has not reported yet.
	ReasonPending ConfiguredReason = "Pending"
	// ReasonRetained means the binding is not Accepted and the live content
	// is kept.
	ReasonRetained ConfiguredReason = "Retained"
	// ReasonNotAccepted means the binding is not Accepted and nothing is live.
	ReasonNotAccepted ConfiguredReason = "NotAccepted"
	// ReasonRenderFailed means the inputs could not be rendered.
	ReasonRenderFailed ConfiguredReason = "RenderFailed"
	// ReasonApplyFailed means the rendered content was rejected on write.
	ReasonApplyFailed ConfiguredReason = "ApplyFailed"
	// ReasonAgentNotReady means there is positive evidence the agent is not
	// running.
	ReasonAgentNotReady ConfiguredReason = "AgentNotReady"
	// ReasonEndpointNotServing means a source endpoint does not serve.
	ReasonEndpointNotServing ConfiguredReason = "EndpointNotServing"
	// ReasonServerTooOld means the agent is newer than the destination server.
	ReasonServerTooOld ConfiguredReason = "ServerTooOld"
	// ReasonNotSelected means the backend does not pick up what was rendered.
	ReasonNotSelected ConfiguredReason = "NotSelected"
)

// Status returns the condition status the reason implies; unknown reasons
// imply False.
func (r ConfiguredReason) Status() metav1.ConditionStatus {
	switch r {
	case ReasonConfigured, ReasonAgentTLSNotVerified, ReasonMaintenancePending:
		return metav1.ConditionTrue
	case ReasonPending, ReasonRetained:
		return metav1.ConditionUnknown
	case ReasonNotAccepted, ReasonRenderFailed, ReasonApplyFailed, ReasonAgentNotReady,
		ReasonEndpointNotServing, ReasonServerTooOld, ReasonNotSelected:
		return metav1.ConditionFalse
	default:
		return metav1.ConditionFalse
	}
}

// MonitoringBindingSpec is written only by core. It is immutable except for
// parameters; classRef and executionMode are set once, when the destination
// and class first resolve.
//
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.classRef) || (has(self.classRef) && self.classRef == oldSelf.classRef)",message="spec.classRef is immutable once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.executionMode) || (has(self.executionMode) && self.executionMode == oldSelf.executionMode)",message="spec.executionMode is immutable once set"
type MonitoringBindingSpec struct {
	// InstanceRef references the Instance in the same namespace. Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.instanceRef is immutable"
	InstanceRef common.ObjectRef `json:"instanceRef"`
	// DestinationRef is copied from the Instance.spec.monitoring.destinations[]
	// entry. Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.destinationRef is immutable"
	DestinationRef common.MonitoringDestinationRef `json:"destinationRef"`
	// ClassRef is copied from the MonitoringDestination once it resolves.
	// +optional
	ClassRef *common.ObjectRef `json:"classRef,omitempty"`
	// ExecutionMode selects the executor that owns the Configured condition.
	// Set once, at first successful resolution.
	// +optional
	ExecutionMode corev1alpha1.MonitoringExecutionMode `json:"executionMode,omitempty"`
	// Parameters are copied from the Instance.spec.monitoring.destinations[]
	// entry.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// MonitoringBindingStatus is written per condition type by its owner.
type MonitoringBindingStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// PodMetadata is the pod metadata the class controller of an
	// ExtensionManaged binding requests per component, written together
	// with Configured. provider-runtime hands the annotations allowed by
	// the class's spec.extensionManaged.podMetadata to the provider, which
	// renders them on the component's pods.
	// +listType=map
	// +listMapKey=component
	// +kubebuilder:validation:MaxItems=16
	// +optional
	PodMetadata []ComponentPodMetadata `json:"podMetadata,omitempty"`
}

// ComponentPodMetadata is the metadata requested for one component's pods.
type ComponentPodMetadata struct {
	// Component is the Instance component name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Component string `json:"component"`
	// Annotations to set on the component's pods.
	// +kubebuilder:validation:MaxProperties=32
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mbind,categories=openeverest
// +kubebuilder:printcolumn:name="Instance",type="string",JSONPath=".spec.instanceRef.name"
// +kubebuilder:printcolumn:name="Destination",type="string",JSONPath=".spec.destinationRef.name"
// +kubebuilder:printcolumn:name="Class",type="string",JSONPath=".spec.classRef.name"
// +kubebuilder:printcolumn:name="Accepted",type="string",JSONPath=".status.conditions[?(@.type==\"Accepted\")].reason"
// +kubebuilder:printcolumn:name="Configured",type="string",JSONPath=".status.conditions[?(@.type==\"Configured\")].reason"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].reason"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Mode",type="string",JSONPath=".spec.executionMode",priority=1

// MonitoringBinding records that OpenEverest has configured one Instance to
// send monitoring data to one MonitoringDestination. Created from
// Instance.spec.monitoring.destinations[]; edit the Instance, not this object.
type MonitoringBinding struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec MonitoringBindingSpec `json:"spec"`
	// +optional
	// +kubebuilder:default={conditions: {{type: "Configured", status: "Unknown", reason: "Pending", message: "Waiting for executor", lastTransitionTime: "1970-01-01T00:00:00Z"}}}
	Status MonitoringBindingStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// MonitoringBindingList contains a list of MonitoringBinding.
type MonitoringBindingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []MonitoringBinding `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(MonitoringBinding), new(MonitoringBindingList))
}
