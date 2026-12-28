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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// ProviderSpec defines the desired state of Provider
// +kubebuilder:validation:XValidation:rule="!has(self.defaultTopology) || (has(self.topologies) && self.defaultTopology in self.topologies)",message="spec.defaultTopology must name one of spec.topologies"
type ProviderSpec struct {
	// DisplayName is the human-readable name of the provider (e.g.
	// "Percona Server for MongoDB"). Clients fall back to the object's name.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	DisplayName string `json:"displayName,omitempty"`

	// Description is a short human-readable description of the provider.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Description string `json:"description,omitempty"`

	// Vendor is the name of the provider's author or organisation.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	Vendor string `json:"vendor,omitempty"`

	// IconData is the provider's icon, inlined as a PNG or WebP data URL so
	// clients can show it without fetching anything.
	// +optional
	IconData common.IconData `json:"iconData,omitempty"`

	// ComponentTypes is the catalog of the software the provider runs,
	// keyed by type name (e.g. "mongod", "pgbouncer"): each type's kind and
	// the versions, with their images, that the provider supports.
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="component type names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	ComponentTypes map[string]ComponentType `json:"componentTypes,omitempty"` //nolint:kubeapilinter // keyed by type name, written only by provider-sdk
	// Components are the components an Instance of this provider can have,
	// keyed by the name Instance.spec.components uses (e.g. "engine",
	// "proxy"), each with the type it runs.
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="component names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	Components map[string]Component `json:"components,omitempty"` //nolint:kubeapilinter // keyed by the component names Instance.spec.components uses
	// Topologies are the deployment shapes the provider supports, keyed by
	// the name Instance.spec.topology.type uses (e.g. "replicaSet",
	// "sharded"): which components each runs, and its parameters.
	// +kubebuilder:validation:MaxProperties=16
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="topology names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	Topologies map[string]Topology `json:"topologies,omitempty"` //nolint:kubeapilinter // keyed by the topology names Instance.spec.topology.type uses

	// DefaultVersion names the bundle in Versions used when an Instance
	// omits Spec.Version.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	DefaultVersion string `json:"defaultVersion,omitempty"`

	// DefaultTopology names the entry in Topologies that the provider runs
	// for an Instance that sets no spec.topology.type, and that clients such
	// as everestctl and the UI pre-select. It is not written into the
	// Instance's spec: the provider-runtime records the topology an Instance
	// resolves to in its status.topology before the provider is first
	// called, and hands the provider an Instance whose spec.topology.type is
	// filled in, so the provider needs no fallback of its own. Changing it
	// moves no Instance whose topology is recorded.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	DefaultTopology string `json:"defaultTopology,omitempty"`

	// Versions defines curated version bundles — named sets of component
	// versions that are known to be mutually compatible. Users reference
	// a bundle via Instance.Spec.Version. If the user does not set a version,
	// the bundle named by DefaultVersion is used automatically. Bundle
	// names are unique.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=256
	Versions []VersionBundle `json:"versions,omitempty"`

	// ParametersSchema declares the OpenAPI v3 schema for the instance-wide
	// parameters payload (Instance.spec.parameters).
	// +optional
	ParametersSchema *common.ParametersSchema `json:"parametersSchema,omitempty"`

	// UISchema holds the UI rendering hints for each topology.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	UISchema *runtime.RawExtension `json:"uiSchema,omitempty"`

	// Secrets defines Secret types this provider supports.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="Secret type names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	Secrets map[string]SecretDefinition `json:"secrets,omitempty"` //nolint:kubeapilinter // keyed by Secret type name, written only by provider-sdk

	// ConfigMaps defines ConfigMap types this provider supports.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="ConfigMap type names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	ConfigMaps map[string]ConfigMapDefinition `json:"configMaps,omitempty"` //nolint:kubeapilinter // keyed by ConfigMap type name, written only by provider-sdk

	// Release identifies this provider release — the shipped unit of
	// controller, bundled operator, and version catalog — and its
	// upgrade-path constraints. It is read by the pre-upgrade preflight.
	// +optional
	Release *Release `json:"release,omitempty"`

	// Monitoring is the provider's monitoring contract: the operator-native
	// integrations it renders itself and what each component type exposes.
	// +optional
	Monitoring *ProviderMonitoring `json:"monitoring,omitempty"`

	// Lifecycle declares the lifecycle operations supported by the provider.
	// Unset means the provider cannot stop Instances, and Instances asking
	// to stop are rejected.
	// +optional
	Lifecycle *ProviderLifecycle `json:"lifecycle,omitempty"`
}

// ProviderLifecycle describes the lifecycle operations a provider supports.
type ProviderLifecycle struct {
	// Stop declares that the provider can stop and start Instances through
	// Instance.spec.lifecycle.runPolicy.
	// +optional
	Stop *ProviderLifecycleStop `json:"stop,omitempty"`
}

// ProviderLifecycleStop declares support for stopping Instances.
type ProviderLifecycleStop struct{}

// Release identifies a provider release and its upgrade-path constraints.
type Release struct {
	// Version is the provider release version (P), populated from the chart
	// appVersion (e.g. "0.3"). Named distinctly from ProviderSpec.Versions
	// (the engine bundle catalog).
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Version string `json:"version,omitempty"`

	// MinUpgradableFrom is the lowest provider release version from which a
	// single-step upgrade to this release is permitted; a lower installed
	// version is blocked and must step through intermediate releases.
	// Empty means no floor.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	MinUpgradableFrom string `json:"minUpgradableFrom,omitempty"`
}

// VersionBundle is a curated set of component versions known to be mutually
// compatible. Provider developers define bundles in definition/versions.yaml.
type VersionBundle struct {
	// Name is the unique identifier for this bundle (e.g. "8.0.12").
	// Users set Instance.Spec.Version to this value to select the bundle.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Components maps component names to their version strings for this bundle.
	// Keys must match component names defined in ProviderSpec.Components.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="component names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	// +kubebuilder:validation:XValidation:rule="self.all(k, size(self[k]) <= 63)",message="component versions must be at most 63 characters"
	Components map[string]string `json:"components,omitempty"`
}

// KindPattern validates every component kind. Kubebuilder markers cannot
// reference constants, so the Pattern markers on ComponentType.Kind,
// MetricsEndpoint.Kind, ConnectionEndpoint.Kind and the items of the
// MonitoringClass requires.kinds must stay identical to it.
const KindPattern = `^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`

// ComponentType is a piece of software the provider runs and the versions
// of it the provider supports.
type ComponentType struct {
	// Kind is the shared classification of the software the component type
	// runs (e.g. "mongodb", "mysql", "haproxy"), matched by monitoring class
	// filters and set on the component's published monitoring endpoints.
	// Databases use OpenTelemetry db.system.name values; unknown kinds are
	// allowed. A type without a kind matches no kind filter.
	// +kubebuilder:validation:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Kind string `json:"kind,omitempty"`

	// DefaultVersion names the entry in Versions used when neither the
	// Instance nor a version bundle selects one.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	DefaultVersion string `json:"defaultVersion,omitempty"`

	// Versions lists the versions of the type the provider supports, each
	// with its container image. Versions are unique.
	// +optional
	// +listType=map
	// +listMapKey=version
	// +kubebuilder:validation:MaxItems=256
	Versions []ComponentVersion `json:"versions,omitempty"`
}

// ComponentVersionStage says where a component version is in its support
// lifecycle.
//
// +kubebuilder:validation:Enum=Preview;Supported;Deprecated
type ComponentVersionStage string

const (
	// ComponentVersionStagePreview is a version offered for evaluation
	// ahead of support: Instances may use it, with a warning that it is not
	// supported for production yet.
	ComponentVersionStagePreview ComponentVersionStage = "Preview"
	// ComponentVersionStageSupported is a version supported for production.
	ComponentVersionStageSupported ComponentVersionStage = "Supported"
	// ComponentVersionStageDeprecated is a version still supported but
	// scheduled for removal.
	ComponentVersionStageDeprecated ComponentVersionStage = "Deprecated"
)

// ComponentVersion is one supported version of a component type.
type ComponentVersion struct {
	// Version is the version an Instance selects in
	// spec.components[].version (e.g. "8.0.12-4").
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Version string `json:"version"`
	// Image is the container image the provider runs for this version.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image,omitempty"`

	// Stage says where the version is in its support lifecycle. Omitted
	// means Supported. Deprecated marks a version as still supported but
	// scheduled for removal: Instances running on it get a proactive warning
	// with a remediation runway instead of a blocked upgrade. More stages may
	// be added, so a client treats one it does not know as Supported.
	// +optional
	Stage ComponentVersionStage `json:"stage,omitempty"`

	// RemovedInVersion is the provider version (P) in which this engine
	// version is dropped. Upgrading the provider to >= this version while
	// an Instance still uses this engine version is a blocking error.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	RemovedInVersion string `json:"removedInVersion,omitempty"`
}

// Component is a component an Instance of the provider can have.
type Component struct {
	// Type names the entry in ProviderSpec.ComponentTypes the component
	// runs.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type,omitempty"`

	// ParametersSchema declares the OpenAPI v3 schema for this component's
	// parameters payload (Instance.spec.components[].parameters).
	// +optional
	ParametersSchema *common.ParametersSchema `json:"parametersSchema,omitempty"`
}

// Topology is a deployment shape the provider supports.
type Topology struct {
	// Components are the components the topology runs, keyed by their
	// name in ProviderSpec.Components. An Instance of the topology must
	// set every component that is not optional.
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, k.matches('^[a-z]([-a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$'))",message="component names must be at most 63 characters, start with a lowercase letter, end with a letter or digit, and contain only letters, digits and hyphens"
	Components map[string]TopologyComponent `json:"components,omitempty"` //nolint:kubeapilinter // keyed by the component names Instance.spec.components uses

	// ParametersSchema declares the OpenAPI v3 schema for topology-specific
	// parameters (Instance.spec.topology.parameters).
	// +optional
	ParametersSchema *common.ParametersSchema `json:"parametersSchema,omitempty"`

	// DefaultPreset names the ClusterInstancePreset that clients such as
	// everestctl and the UI start from when they create an Instance of this
	// topology. They copy its values into the Instance; the server never
	// applies it. A name that matches no ClusterInstancePreset means the
	// topology has no default preset.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	DefaultPreset string `json:"defaultPreset,omitempty"`
}

// TopologyComponent is a component of a topology.
type TopologyComponent struct {
	// Optional lets an Instance of the topology leave the component out.
	// +optional
	Optional bool `json:"optional,omitempty"` //nolint:kubeapilinter // a genuine binary

	// SupportedFields declares which ComponentSpec fields this component
	// honours in this topology, as an OpenAPI v3 schema over ComponentSpec's
	// own properties. A property is declared if and only if the provider
	// reads it, at any depth, so a component may honour part of a grouped
	// field such as schedulingPolicy. Constraints the provider enforces
	// (required, bounds) are expressed with the same schema vocabulary.
	//
	// Applicability is declared per topology because core fields configure
	// the deployment, and the deployment shape is what a topology chooses.
	//
	// When unset, no constraint is placed on the component and every field
	// is accepted, which is the behaviour of providers that do not declare.
	// +optional
	SupportedFields *common.ParametersSchema `json:"supportedFields,omitempty"`
}

// SecretDefinition describes a Secret type that a provider supports.
type SecretDefinition struct {
	// Type is the Kubernetes Secret type of secrets created for this
	// definition. The clients use it to encode input into Secret data.
	// +kubebuilder:default=Opaque
	// +optional
	// +kubebuilder:validation:XValidation:rule="size(self) <= 253",message="must be at most 253 characters"
	Type corev1.SecretType `json:"type,omitempty"`

	// UISchema holds UI rendering hints for the secret creation form.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	UISchema *runtime.RawExtension `json:"uiSchema,omitempty"`

	// ParametersSchema declares the OpenAPI v3 schema for validating secret data/stringData.
	// +optional
	ParametersSchema *common.ParametersSchema `json:"parametersSchema,omitempty"`
}

// ConfigMapDefinition describes a ConfigMap type that a provider supports.
type ConfigMapDefinition struct {
	// UISchema holds UI rendering hints for the configmap creation form.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	UISchema *runtime.RawExtension `json:"uiSchema,omitempty"`

	// ParametersSchema declares the OpenAPI v3 schema for validating configmap data/binaryData.
	// +optional
	ParametersSchema *common.ParametersSchema `json:"parametersSchema,omitempty"`
}

// ProviderStatus defines the observed state of Provider.
type ProviderStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ContractVersion is the contract version of the provider build that
	// last started: the OpenEverest release that build was made against.
	// The provider's runtime writes it from the version it links, once it
	// is allowed to start. It is metadata for the compatibility checks,
	// not something to set by hand.
	//
	// It states what actually runs, which the openeverest.io/contract-version
	// annotation, written by the chart, cannot do when an image is
	// overridden. It also tells a restart from a new rollout: a build with
	// this version starts without a check, so a pod restart or a node drain
	// never stops a provider that already runs, while a build with another
	// version waits, unready, until the installed OpenEverest supports it.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	ContractVersion string `json:"contractVersion,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=pr;prv;prov,categories=openeverest
// +kubebuilder:printcolumn:name="Display Name",type="string",JSONPath=".spec.displayName"
// +kubebuilder:printcolumn:name="Release",type="string",JSONPath=".spec.release.version"
// +kubebuilder:printcolumn:name="Default Version",type="string",JSONPath=".spec.defaultVersion"
// +kubebuilder:printcolumn:name="Default Topology",type="string",JSONPath=".spec.defaultTopology"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// Provider is the Schema for the providers API
type Provider struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec ProviderSpec `json:"spec"`
	// +optional
	Status ProviderStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ProviderList contains a list of Provider
type ProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Provider `json:"items"`
}

func init() {
	objectTypes = append(objectTypes, new(Provider), new(ProviderList))
}
