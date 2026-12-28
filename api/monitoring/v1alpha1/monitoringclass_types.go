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
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// Condition types for MonitoringClass.
const (
	// MonitoringClassConditionAccepted is set by the controller serving the
	// class once it has claimed it. It defaults to Unknown so a class nobody
	// claims is visibly unusable.
	MonitoringClassConditionAccepted = "Accepted"
)

// MonitoringClassSpec defines the desired state of MonitoringClass.
//
// +kubebuilder:validation:XValidation:rule="has(self.providerManaged) || has(self.extensionManaged)",message="a MonitoringClass must declare at least one fulfilment block (providerManaged or extensionManaged)"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.providerManaged) || has(self.providerManaged)",message="spec.providerManaged cannot be removed once set"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.extensionManaged) || has(self.extensionManaged)",message="spec.extensionManaged cannot be removed once set"
type MonitoringClassSpec struct {
	// ControllerName is the controller that claims the class and sets its
	// Accepted condition, as GatewayClass.spec.controllerName: a
	// domain-qualified path (e.g. "openeverest.io/monitoring-pmm"). One
	// controller may claim several classes. Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+/[a-z0-9]([-a-z0-9._]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.controllerName is immutable"
	ControllerName string `json:"controllerName"`
	// DisplayName is a human-readable name for the monitoring technology.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Description describes the monitoring technology.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Description string `json:"description,omitempty"`
	// ProviderManaged declares that providers whose engine operator natively
	// integrates this technology render it themselves inside Sync. Matched
	// against Provider.spec.monitoring.integrations.
	// +optional
	ProviderManaged *ProviderManagedFulfilment `json:"providerManaged,omitempty"`
	// ExtensionManaged declares that the class controller wires the backend
	// from the provider's monitoring contract alone
	// (Instance.status.monitoring.sources).
	// +optional
	ExtensionManaged *ExtensionManagedFulfilment `json:"extensionManaged,omitempty"`
	// DestinationParametersSchema validates MonitoringDestination.spec.parameters.
	// +optional
	DestinationParametersSchema *common.ParametersSchema `json:"destinationParametersSchema,omitempty"`
	// InstanceParametersSchema validates
	// Instance.spec.monitoring.destinations[].parameters.
	// +optional
	InstanceParametersSchema *common.ParametersSchema `json:"instanceParametersSchema,omitempty"`
	// AuthModes lists the authentication methods a MonitoringDestination of
	// this class can use. A mode the class defines is Secret-backed and lists
	// its credentials keys; WorkloadIdentity and Anonymous are reserved by
	// core and take no Secret.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	AuthModes []common.AuthMode `json:"authModes"`
	// UISchema holds free-form form-rendering hints consumed only by the UI,
	// grouped by the form they decorate (destination, instance, and
	// credentials keyed by authentication mode).
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	UISchema *runtime.RawExtension `json:"uiSchema,omitempty"`
}

// ProviderManagedFulfilment describes how a provider renders this class
// through its engine operator's native integration.
type ProviderManagedFulfilment struct {
	// Integration is the integration name providers declare in
	// Provider.spec.monitoring.integrations (e.g. "pmm"). Immutable.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.providerManaged.integration is immutable"
	Integration string `json:"integration"`
	// AgentImage is the agent image the provider renders into the engine
	// pods. It is admin-controlled: only class writers can change what runs
	// next to the data volumes.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[^\s]+$`
	AgentImage string `json:"agentImage"`
	// AgentVersion is the semantic version (SemVer 2.0, without a "v"
	// prefix, e.g. "3.8.0") of AgentImage, matched against
	// Provider.spec.monitoring.integrations.<integration>.agentVersions.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`
	AgentVersion string `json:"agentVersion"`
}

// ExtensionManagedFulfilment describes what a provider must expose for the
// class controller to wire the backend from the monitoring contract.
type ExtensionManagedFulfilment struct {
	// Requires lists the source capabilities a component must satisfy to
	// be eligible for this class.
	// +optional
	Requires SourceRequirements `json:"requires,omitzero"`
	// Signals lists the source signals this class consumes when a provider
	// publishes them, in addition to those Requires names. When omitted,
	// the signals are those Requires names. Put a signal in Requires
	// instead only when the class cannot work without every eligible
	// provider publishing it: a class that merely can use logs lists them
	// here, or it drops every provider without logs.
	// +optional
	Signals *SourceSignals `json:"signals,omitempty"`
	// PodMetadata lets the class controller request annotations on the
	// pods of bound Instances (status.podMetadata of its bindings), for
	// backends whose agents discover databases through pod annotations. The
	// provider renders them into the pod templates, which rolls the pods.
	// When set, only component types declaring podMetadata: Supported are
	// eligible.
	// +optional
	PodMetadata *PodMetadataPolicy `json:"podMetadata,omitempty"`
}

// SourceSignals lists monitoring data an ExtensionManaged class consumes.
type SourceSignals struct {
	// Metrics consumes OpenMetrics endpoints.
	// +optional
	Metrics *MetricsSignal `json:"metrics,omitempty"`
	// Logs consumes container log streams.
	// +optional
	Logs *LogsSignal `json:"logs,omitempty"`
}

// MetricsSignal configures how a class consumes OpenMetrics endpoints. It
// has no options yet.
type MetricsSignal struct{}

// LogsSignal configures how a class consumes log streams. It has no options
// yet.
type LogsSignal struct{}

// EffectiveSignals returns the signals the class consumes: those it declares
// plus those Requires names, so a class without Signals consumes what it
// requires and one that requires a signal never leaves it out.
func (f *ExtensionManagedFulfilment) EffectiveSignals() SourceSignals {
	if f == nil {
		return SourceSignals{}
	}
	signals := SourceSignals{}
	if f.Signals != nil {
		signals = *f.Signals
	}
	if f.Requires.Metrics != nil && signals.Metrics == nil {
		signals.Metrics = &MetricsSignal{}
	}
	if f.Requires.Logs != nil && signals.Logs == nil {
		signals.Logs = &LogsSignal{}
	}
	return signals
}

// PodMetadataPolicy bounds what a class controller may put on database pods.
type PodMetadataPolicy struct {
	// AnnotationPrefixes are the annotation key prefixes the class
	// controller may request, each a DNS subdomain followed by "/"
	// (e.g. "coroot.com/"). Kubernetes and OpenEverest prefixes are
	// reserved.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+/$`
	// +kubebuilder:validation:XValidation:rule="self.all(p, !(p.endsWith('kubernetes.io/') || p.endsWith('k8s.io/') || p.endsWith('openeverest.io/')))",message="kubernetes.io, k8s.io and openeverest.io prefixes are reserved"
	// +listType=set
	AnnotationPrefixes []string `json:"annotationPrefixes"`
}

// AllowsAnnotation reports whether key falls under one of the prefixes.
func (p *PodMetadataPolicy) AllowsAnnotation(key string) bool {
	if p == nil {
		return false
	}
	return slices.ContainsFunc(p.AnnotationPrefixes, func(prefix string) bool {
		return len(key) > len(prefix) && strings.HasPrefix(key, prefix)
	})
}

// SourceRequirements is matched against
// Provider.spec.monitoring.componentTypes.<type> and the type's kind: a
// component is eligible when it meets every requirement set and its kind is
// listed in kinds, if set. A requirement is set by its presence
// (metrics: {}), like the signals in SourceSignals, so it can grow options.
type SourceRequirements struct {
	// Metrics requires the component to expose OpenMetrics
	// (metrics: Native or Exporter).
	// +optional
	Metrics *MetricsRequirement `json:"metrics,omitempty"`
	// Connection requires the component to accept native-protocol
	// connections from monitoring agents (connection: Supported).
	// +optional
	Connection *ConnectionRequirement `json:"connection,omitempty"`
	// Logs requires the component to publish log streams
	// (logs.source: Native or Sidecar).
	// +optional
	Logs *LogsRequirement `json:"logs,omitempty"`
	// Kinds, when set, makes only the components whose type's kind
	// (Provider.spec.componentTypes.<type>.kind) is listed eligible. Empty
	// means any kind.
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +optional
	// +kubebuilder:validation:items:MaxLength=253
	Kinds []string `json:"kinds,omitempty"`
}

// MetricsRequirement is the requirement that a component exposes
// OpenMetrics. It has no options yet.
type MetricsRequirement struct{}

// ConnectionRequirement is the requirement that a component accepts
// native-protocol connections from monitoring agents. It has no options
// yet.
type ConnectionRequirement struct{}

// LogsRequirement is the requirement that a component publishes log
// streams. It has no options yet.
type LogsRequirement struct{}

// FindAuthMode returns the class's authentication mode named name, or nil.
func (s *MonitoringClassSpec) FindAuthMode(name string) *common.AuthMode {
	i := slices.IndexFunc(s.AuthModes, func(m common.AuthMode) bool { return m.Name == name })
	if i < 0 {
		return nil
	}
	return &s.AuthModes[i]
}

// AuthModeNames returns the names of the class's authentication modes.
func (s *MonitoringClassSpec) AuthModeNames() []string {
	names := make([]string, 0, len(s.AuthModes))
	for _, m := range s.AuthModes {
		names = append(names, m.Name)
	}
	return names
}

// Disruption is what enabling a class does to the pods of an Instance.
//
// +kubebuilder:validation:Enum=None;RollingRestart
type Disruption string

const (
	// DisruptionNone means the pods are not touched.
	DisruptionNone Disruption = "None"
	// DisruptionRollingRestart means the pods restart one at a time.
	DisruptionRollingRestart Disruption = "RollingRestart"
)

// ProviderCompatibility is the class's compatibility with one Provider,
// computed by core from Provider.spec.monitoring, the kinds of
// Provider.spec.componentTypes and the class's Accepted condition. It is
// the verdict every class kind publishes, plus how a Compatible class runs
// for the Provider's Instances.
//
// +kubebuilder:validation:XValidation:rule="self.compatibility == 'Compatible' ? (has(self.mode) && has(self.disruption)) : (!has(self.mode) && !has(self.disruption))",message="mode and disruption are set when, and only when, compatibility is Compatible"
type ProviderCompatibility struct {
	common.ProviderVerdict `json:",inline"`

	// Mode is the execution mode a binding of this class gets for the
	// Provider's Instances. Set when, and only when, Compatibility is
	// Compatible.
	// +optional
	Mode corev1alpha1.MonitoringExecutionMode `json:"mode,omitempty"`
	// Disruption is the worst that enabling the class does to the pods of
	// one of the Provider's Instances. Set when, and only when,
	// Compatibility is Compatible.
	// +optional
	Disruption Disruption `json:"disruption,omitempty"`
}

// CurrentProviderCompatibility returns the status.providers entry for the
// Provider called name, or nil when there is none or it was computed for
// another generation of the class, which a client treats as Pending.
func (c *MonitoringClass) CurrentProviderCompatibility(name string) *ProviderCompatibility {
	i := slices.IndexFunc(c.Status.Providers, func(p ProviderCompatibility) bool { return p.Name == name })
	if i < 0 || c.Status.Providers[i].ClassGeneration != c.Generation {
		return nil
	}
	return &c.Status.Providers[i]
}

// MonitoringClassStatus defines the observed state of MonitoringClass. It
// has two writers, each applying only its own fields: the claiming
// controller owns the Accepted condition and core owns providers.
type MonitoringClassStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// Providers is the compatibility of this class with every installed
	// Provider.
	// +listType=map
	// +listMapKey=name
	// +optional
	// +kubebuilder:validation:MaxItems=64
	Providers []ProviderCompatibility `json:"providers,omitempty"` //nolint:kubeapilinter // the required name key is in the inlined common.ProviderVerdict, which the linter does not follow
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=mclass,categories=openeverest
// +kubebuilder:printcolumn:name="Display Name",type="string",JSONPath=".spec.displayName"
// +kubebuilder:printcolumn:name="Controller",type="string",JSONPath=".spec.controllerName"
// +kubebuilder:printcolumn:name="Accepted",type="string",JSONPath=".status.conditions[?(@.type==\"Accepted\")].reason"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63",message="a MonitoringClass name must be at most 63 characters"

// MonitoringClass is one monitoring technology, claimed by the out-of-tree
// controller that serves it.
type MonitoringClass struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec MonitoringClassSpec `json:"spec"`
	// +optional
	// +kubebuilder:default={conditions: {{type: "Accepted", status: "Unknown", reason: "Pending", message: "Waiting for controller", lastTransitionTime: "1970-01-01T00:00:00Z"}}}
	Status MonitoringClassStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// MonitoringClassList contains a list of MonitoringClass.
type MonitoringClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []MonitoringClass `json:"items"`
}

func init() { //nolint:gochecknoinits // kubebuilder scheme registration convention
	objectTypes = append(objectTypes, new(MonitoringClass), new(MonitoringClassList))
}
