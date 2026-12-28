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
	"k8s.io/apimachinery/pkg/util/intstr"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

// MonitoringExecutionMode says who renders a monitoring binding.
//
// +kubebuilder:validation:Enum=ProviderManaged;ExtensionManaged
type MonitoringExecutionMode string

const (
	// MonitoringExecutionModeProviderManaged means the provider renders the
	// engine operator's native integration inside Sync.
	MonitoringExecutionModeProviderManaged MonitoringExecutionMode = "ProviderManaged"
	// MonitoringExecutionModeExtensionManaged means the class controller wires
	// the backend from Instance.status.monitoring.sources.
	MonitoringExecutionModeExtensionManaged MonitoringExecutionMode = "ExtensionManaged"
)

// Keys of every monitoring credential Secret listed in
// MonitoringSources.credentials.
const (
	CredentialSecretKeyUsername = "username"
	CredentialSecretKeyPassword = "password"
)

// CredentialProfileMonitor is the well-known credential profile of the user
// monitoring and query analysis agents log in with: what the engine's own
// monitoring agents (PMM) get, which may read data but never writes it (e.g.
// MongoDB clusterMonitor plus read on local, PostgreSQL pg_monitor and
// pg_read_all_data, the monitor user of the MySQL operators).
// Connection endpoints that monitoring agents log in to name it.
const CredentialProfileMonitor = "monitor"

// InstanceMonitoringSpec configures what the Instance exposes for monitoring
// and where it sends monitoring data.
type InstanceMonitoringSpec struct {
	// Sources configures the monitoring sources the Instance runs whether or
	// not a destination needs them.
	// +optional
	Sources *InstanceMonitoringSources `json:"sources,omitempty"`
	// Destinations lists the MonitoringDestinations this Instance sends to.
	// Core creates one MonitoringBinding per entry.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:XValidation:rule="self.all(a, self.exists_one(b, b.destinationRef.name == a.destinationRef.name))",message="each MonitoringDestination may be listed at most once"
	// +optional
	Destinations []InstanceMonitoringDestination `json:"destinations,omitempty"`
}

// InstanceMonitoringSources configures the Instance's monitoring sources, one
// key per signal.
type InstanceMonitoringSources struct {
	// Metrics configures the Instance's OpenMetrics endpoints.
	// +optional
	Metrics *InstanceMetricsSource `json:"metrics,omitempty"`
	// Logs configures the Instance's log streams.
	// +optional
	Logs *InstanceLogsSource `json:"logs,omitempty"`
}

// InstanceMetricsSource configures when the Instance serves OpenMetrics.
type InstanceMetricsSource struct {
	// Policy says when the provider runs the exporters and turns on the
	// optional metrics endpoints of the Instance's components. OnDemand runs
	// them while a destination's class needs metrics. Always runs them
	// without a destination, for scrapers that OpenEverest does not
	// configure. The serving endpoints are listed in
	// status.monitoring.sources.metrics.
	// +kubebuilder:default=OnDemand
	// +optional
	Policy MonitoringSourcePolicy `json:"policy,omitempty"`
}

// InstanceLogsSource configures when the Instance streams its file-based
// logs.
type InstanceLogsSource struct {
	// Policy says when the provider runs the tailers that stream the
	// file-based logs (logs.source: Sidecar) of the Instance's components.
	// OnDemand runs them while a destination's class consumes logs. Always
	// runs them without a destination, for log collectors that OpenEverest
	// does not configure. Logs a component already writes to its containers'
	// stdout (logs.source: Native) are published whatever the policy. Which
	// logs the engine writes (e.g. the slow log) stays with the engine
	// configuration. The streams being written are listed in
	// status.monitoring.sources.logs.
	// +kubebuilder:default=OnDemand
	// +optional
	Policy MonitoringSourcePolicy `json:"policy,omitempty"`
}

// MonitoringSourcePolicy says when the provider runs a monitoring source.
//
// +kubebuilder:validation:Enum=OnDemand;Always
type MonitoringSourcePolicy string

const (
	// MonitoringSourcePolicyOnDemand runs the source while a destination's
	// class needs it.
	MonitoringSourcePolicyOnDemand MonitoringSourcePolicy = "OnDemand"
	// MonitoringSourcePolicyAlways runs the source whether or not a
	// destination needs it.
	MonitoringSourcePolicyAlways MonitoringSourcePolicy = "Always"
)

// GetMetricsSourcePolicy returns spec.monitoring.sources.metrics.policy, or
// OnDemand when it is not set.
func (in *Instance) GetMetricsSourcePolicy() MonitoringSourcePolicy {
	m := in.Spec.Monitoring
	if m == nil || m.Sources == nil || m.Sources.Metrics == nil || m.Sources.Metrics.Policy == "" {
		return MonitoringSourcePolicyOnDemand
	}
	return m.Sources.Metrics.Policy
}

// GetLogsSourcePolicy returns spec.monitoring.sources.logs.policy, or
// OnDemand when it is not set.
func (in *Instance) GetLogsSourcePolicy() MonitoringSourcePolicy {
	m := in.Spec.Monitoring
	if m == nil || m.Sources == nil || m.Sources.Logs == nil || m.Sources.Logs.Policy == "" {
		return MonitoringSourcePolicyOnDemand
	}
	return m.Sources.Logs.Policy
}

// InstanceMonitoringDestination sends the Instance's monitoring data to one
// MonitoringDestination.
type InstanceMonitoringDestination struct {
	// Name identifies the entry within the Instance; it is the key of
	// status.monitoring.destinations[] and part of the MonitoringBinding name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// DestinationRef references the MonitoringDestination in the Instance's
	// namespace.
	// +kubebuilder:validation:Required
	DestinationRef common.MonitoringDestinationRef `json:"destinationRef"`
	// Parameters are validated against the class's instanceParametersSchema.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Parameters *runtime.RawExtension `json:"parameters,omitempty"`
}

// InstanceMonitoringStatus is written only by provider-runtime: sources is
// what the Instance exposes, destinations mirrors spec.monitoring.
type InstanceMonitoringStatus struct {
	// Sources is the per-Instance publication of the provider's monitoring
	// contract, consumed by ExtensionManaged class controllers.
	// +optional
	Sources *MonitoringSources `json:"sources,omitempty"`
	// Destinations has one entry per spec.monitoring.destinations[] entry.
	// +listType=map
	// +listMapKey=name
	// +optional
	// +kubebuilder:validation:MaxItems=8
	Destinations []InstanceMonitoringDestinationStatus `json:"destinations,omitempty"`
}

// Condition types of an Instance.status.monitoring.destinations[] entry.
const (
	// MonitoringEntryConditionConfigured mirrors the binding's Configured
	// condition; False when the binding is not Accepted, Unknown while it is
	// missing or pending. It means configuration was handed to the agent
	// path, not that data flows.
	MonitoringEntryConditionConfigured = "Configured"
	// MonitoringEntryConditionReady is derived like the binding's Ready
	// condition: True when the entry is Configured and its destination is
	// Ready, so a destination that rejects the credentials or cannot be
	// reached shows on the Instance.
	MonitoringEntryConditionReady = "Ready"
)

// InstanceMonitoringDestinationStatus is the read-only summary of one entry,
// mirrored from its MonitoringBinding.
type InstanceMonitoringDestinationStatus struct {
	// Name matches spec.monitoring.destinations[].name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Mode is the resolved execution mode.
	// +optional
	Mode MonitoringExecutionMode `json:"mode,omitempty"`
	// Conditions are the entry's Configured and Ready conditions.
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// MetricsSource states how a component type exposes OpenMetrics.
//
// +kubebuilder:validation:Enum=Native;Exporter;None
type MetricsSource string

const (
	// MetricsSourceNative means the component's own process serves
	// OpenMetrics.
	MetricsSourceNative MetricsSource = "Native"
	// MetricsSourceExporter means the provider can run an exporter for it.
	MetricsSourceExporter MetricsSource = "Exporter"
	// MetricsSourceNone means no metrics are available.
	MetricsSourceNone MetricsSource = "None"
)

// LogsSource states how a component type's logs reach a container stream.
//
// +kubebuilder:validation:Enum=Native;Sidecar
type LogsSource string

const (
	// LogsSourceNative means the component's logs are already written to
	// its containers' stdout and stderr.
	LogsSourceNative LogsSource = "Native"
	// LogsSourceSidecar means the provider can run a tailer sidecar that
	// streams the component's file-based logs (e.g. slow or audit logs) to
	// its stdout. Starting it rolls the pods.
	LogsSourceSidecar LogsSource = "Sidecar"
)

// ConnectionSupport states whether monitoring agents can connect to a
// component type over its native protocol.
//
// +kubebuilder:validation:Enum=Supported;None
type ConnectionSupport string

const (
	// ConnectionSupported means the provider publishes connection endpoints
	// and a monitor credential for the component type.
	ConnectionSupported ConnectionSupport = "Supported"
	// ConnectionNone means agents cannot connect to the component type.
	ConnectionNone ConnectionSupport = "None"
)

// PodMetadataSupport states whether the provider renders requested pod
// annotations into a component type's pods.
//
// +kubebuilder:validation:Enum=Supported;None
type PodMetadataSupport string

const (
	// PodMetadataSupported means the provider renders the annotations
	// returned by Context.MonitoringPodAnnotations into the component type's
	// pods.
	PodMetadataSupported PodMetadataSupport = "Supported"
	// PodMetadataNone means requested annotations do not reach the
	// component type's pods.
	PodMetadataNone PodMetadataSupport = "None"
)

// ProviderMonitoring is the provider's static monitoring contract.
type ProviderMonitoring struct {
	// Integrations lists the operator-native monitoring integrations the
	// provider renders itself, keyed by integration name (e.g. "pmm").
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	Integrations map[string]MonitoringIntegration `json:"integrations,omitempty"` //nolint:kubeapilinter // keyed by integration name, written only by provider-sdk
	// ComponentTypes declares what each component type exposes, keyed by
	// component type (the software), not by component name.
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	ComponentTypes map[string]MonitoringComponentType `json:"componentTypes,omitempty"` //nolint:kubeapilinter // keyed by component type, as spec.componentTypes is
}

// MonitoringIntegration describes one operator-native integration.
type MonitoringIntegration struct {
	// AgentVersions is the semver range of agent versions the provider can
	// render (e.g. ">=3.0.0 <4.0.0").
	// +optional
	// +kubebuilder:validation:MaxLength=128
	AgentVersions string `json:"agentVersions,omitempty"`
	// AuthModes lists the authentication modes of the integration's
	// MonitoringClass the provider can render. A destination whose mode is
	// not listed is not bound.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:Pattern=`^[A-Z][A-Za-z0-9]{0,62}$`
	// +listType=set
	// +optional
	// +kubebuilder:validation:items:MaxLength=63
	AuthModes []string `json:"authModes,omitempty"`
	// DestinationParametersSchema is the schema of MonitoringDestination
	// parameters in the integration contract version the provider was built
	// with, generated by provider-sdk. Core will check destination parameters
	// against it as well as against the class.
	// +optional
	DestinationParametersSchema *common.ParametersSchema `json:"destinationParametersSchema,omitempty"`
	// InstanceParametersSchema is the schema of
	// Instance.spec.monitoring.destinations[].parameters in the integration
	// contract version the provider was built with, generated by
	// provider-sdk. Core will check entry parameters against it as well as
	// against the class.
	// +optional
	InstanceParametersSchema *common.ParametersSchema `json:"instanceParametersSchema,omitempty"`
}

// MonitoringComponentType declares what one component type exposes. The
// component type's kind is declared on Provider.spec.componentTypes.
type MonitoringComponentType struct {
	// Metrics states how the component exposes OpenMetrics.
	// +kubebuilder:default=None
	// +optional
	Metrics MetricsSource `json:"metrics,omitempty"`
	// Logs describes the container log streams the component provides.
	// Omitted when the component has none.
	// +optional
	Logs *MonitoringComponentLogs `json:"logs,omitempty"`
	// Connection states whether monitoring agents can connect to the
	// component over its native protocol, with the monitor credential.
	// +kubebuilder:default=None
	// +optional
	Connection ConnectionSupport `json:"connection,omitempty"`
	// PodMetadata states whether the provider renders the pod annotations
	// monitoring classes request (Context.MonitoringPodAnnotations) into the
	// pods of the component type.
	// +kubebuilder:default=None
	// +optional
	PodMetadata PodMetadataSupport `json:"podMetadata,omitempty"`
}

// MonitoringComponentLogs describes the log streams one component type can
// publish.
type MonitoringComponentLogs struct {
	// Source states how the component's logs reach a container stream.
	// +kubebuilder:validation:Required
	Source LogsSource `json:"source"`
	// Types lists every kind of log that can appear in the component's
	// streams. Consumers must explicitly select sensitive types.
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	Types []MonitoringLogType `json:"types"`
}

// MonitoringLogType describes one type of log a component can publish.
type MonitoringLogType struct {
	// Type identifies the log using a shared name such as "audit", or an
	// engine-specific name such as "postgresql/pgbackrest".
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	Type string `json:"type"`
	// Sensitive excludes this type from an unfiltered destination.
	// +optional
	Sensitive bool `json:"sensitive,omitempty"` //nolint:kubeapilinter // a genuine binary
}

// MonitoringSources is the per-Instance publication of the monitoring
// contract, computed by the provider and validated and written by
// provider-runtime. Signals are keys: metrics and logs.
type MonitoringSources struct {
	// Identity carries the labels every monitoring class must attach so
	// destinations can tell Instances and clusters apart. Stamped by the
	// runtime.
	// +optional
	Identity MonitoringIdentity `json:"identity,omitzero"`
	// Credentials lists the Instance-owned monitoring credential Secrets by
	// profile.
	// +listType=map
	// +listMapKey=profile
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Credentials []MonitoringCredential `json:"credentials,omitempty"`
	// Metrics lists the OpenMetrics endpoints that are currently serving.
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Metrics []MetricsEndpoint `json:"metrics,omitempty"`
	// Connections lists the endpoints monitoring agents connect to over the
	// engine's native protocol (e.g. agents discovering databases through
	// pod annotations), one per serving component.
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Connections []ConnectionEndpoint `json:"connections,omitempty"`
	// Logs lists the log streams that are currently being written.
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Logs []LogStream `json:"logs,omitempty"`
}

// MonitoringIdentity identifies the Instance towards monitoring destinations.
type MonitoringIdentity struct {
	// ClusterID is the UID of the kube-system namespace.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	ClusterID string `json:"clusterId,omitempty"`
	// Labels are the identity labels (openeverest_instance,
	// openeverest_namespace, openeverest_provider, k8s_cluster_id).
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	Labels map[string]string `json:"labels,omitempty"`
}

// MonitoringCredential references one Instance-owned monitoring credential
// Secret. The Secret's keys are fixed: "username" (CredentialSecretKeyUsername)
// and "password" (CredentialSecretKeyPassword).
type MonitoringCredential struct {
	// Profile names the credential profile (e.g. "metrics").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Profile string `json:"profile"`
	// SecretRef references the Secret in the Instance's namespace holding
	// the "username" and "password" keys.
	// +kubebuilder:validation:Required
	SecretRef common.SecretRef `json:"secretRef"`
}

// MetricsEndpoint describes one OpenMetrics scrape target. It matches the
// Prometheus Operator PodMetricsEndpoint on every field they share; scrape
// policy (interval, timeout, relabelings) belongs to the destination.
type MetricsEndpoint struct {
	// Component is the Instance component name (e.g. "engine", "proxy").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Component string `json:"component"`
	// Kind is the kind of the component's type
	// (Provider.spec.componentTypes.<type>.kind), set by provider-runtime.
	// A provider may leave it empty; an endpoint it computes with another
	// kind is not published.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=253
	Kind string `json:"kind"`
	// PodSelector selects the pods serving the endpoint.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=32
	PodSelector map[string]string `json:"podSelector"`
	// Port is the container port, by name or number.
	// +kubebuilder:validation:Required
	Port intstr.IntOrString `json:"port"`
	// Path is the HTTP path.
	// +kubebuilder:default="/metrics"
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Path string `json:"path,omitempty"`
	// Scheme is "http" or "https".
	// +kubebuilder:validation:Enum=http;https
	// +kubebuilder:default=http
	// +optional
	Scheme string `json:"scheme,omitempty"`
	// TLS describes how to verify an https endpoint.
	// +optional
	TLS *MetricsEndpointTLS `json:"tls,omitempty"`
	// Auth names the credential profile the scraper must authenticate with.
	// +optional
	Auth *MetricsEndpointAuth `json:"auth,omitempty"`
	// Params are extra scrape query parameters (e.g. target for /probe).
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	Params map[string][]string `json:"params,omitempty"` //nolint:kubeapilinter // mirrors the Prometheus Operator PodMetricsEndpoint params
}

// MetricsEndpointTLS describes how to verify an https endpoint and, for an
// endpoint that requires mutual TLS, the client certificate to present.
type MetricsEndpointTLS struct {
	common.TLSConfig `json:",inline"`

	// ServerName overrides the expected server name.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ServerName string `json:"serverName,omitempty"`
	// ClientCertificateSecretRef references a kubernetes.io/tls Secret
	// (keys tls.crt and tls.key) the scraper presents as a client
	// certificate, for an endpoint that requires mutual TLS.
	// +optional
	ClientCertificateSecretRef *common.SecretRef `json:"clientCertificateSecretRef,omitempty"`
}

// MetricsEndpointAuth names the credential profile a scraper authenticates with.
type MetricsEndpointAuth struct {
	// CredentialProfile matches MonitoringSources.credentials[].profile.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	CredentialProfile string `json:"credentialProfile"`
}

// ConnectionEndpoint is one component's native-protocol endpoint, reached on
// each selected pod directly (not through a proxy or a Service), so agents
// collect per-instance statistics.
type ConnectionEndpoint struct {
	// Component is the Instance component name (e.g. "engine").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Component string `json:"component"`
	// Kind is the kind of the component's type
	// (Provider.spec.componentTypes.<type>.kind), set by provider-runtime.
	// A provider may leave it empty; an endpoint it computes with another
	// kind is not published.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=253
	Kind string `json:"kind"`
	// PodSelector selects the pods serving the endpoint.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=32
	PodSelector map[string]string `json:"podSelector"`
	// Container is the name of the container serving the endpoint, for
	// agents that address containers (e.g. Datadog Autodiscovery).
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Container string `json:"container,omitempty"`
	// Port is the container port, by name or number.
	// +kubebuilder:validation:Required
	Port intstr.IntOrString `json:"port"`
	// TLS is set when the endpoint accepts TLS connections; absent means
	// plaintext only.
	// +optional
	TLS *ConnectionTLS `json:"tls,omitempty"`
	// Auth names the credential profile agents log in with, normally
	// CredentialProfileMonitor.
	// +optional
	Auth *MetricsEndpointAuth `json:"auth,omitempty"`
}

// ConnectionTLS describes TLS on a connection endpoint. It is published
// whenever the endpoint accepts TLS, not only when it requires it, so that
// moving Mode to Required does not change what agents are configured with.
type ConnectionTLS struct {
	// Mode says whether the endpoint rejects connections without TLS
	// (Required) or also accepts them (Optional). Omitted means Optional.
	// More modes may be added, so a client treats one it does not know as
	// Required.
	// +optional
	Mode ConnectionTLSMode `json:"mode,omitempty"`
	// CA is the PEM bundle that verifies the server certificate. Server
	// certificates name Services, not pod IPs, so agents verify the chain
	// only.
	// +optional
	CA *common.CABundleSource `json:"ca,omitempty"`
	// ClientCertificateSecretRef references a kubernetes.io/tls Secret
	// (keys tls.crt and tls.key) agents present as a client certificate.
	// +optional
	ClientCertificateSecretRef *common.SecretRef `json:"clientCertificateSecretRef,omitempty"`
}

// ConnectionTLSMode says whether a connection endpoint requires TLS.
//
// +kubebuilder:validation:Enum=Required;Optional
type ConnectionTLSMode string

const (
	// ConnectionTLSRequired means the endpoint rejects connections without
	// TLS.
	ConnectionTLSRequired ConnectionTLSMode = "Required"
	// ConnectionTLSOptional means the endpoint accepts connections with and
	// without TLS.
	ConnectionTLSOptional ConnectionTLSMode = "Optional"
)

// LogStream describes one log stream: the stdout and stderr of one container
// of the selected pods. It never names a file, so collectors read only the
// node's pod logs and need no access to data volumes; a provider streams a
// file-based log through a container (e.g. a tailer sidecar) to publish it.
//
// +kubebuilder:validation:XValidation:rule="!has(self.multilineStart) || self.format == 'Text'",message="multilineStart is only allowed with format Text"
type LogStream struct {
	// Component is the Instance component name (e.g. "engine", "proxy").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=63
	Component string `json:"component"`
	// Kind is the kind of the component's type
	// (Provider.spec.componentTypes.<type>.kind), set by provider-runtime.
	// A provider may leave it empty; a stream it computes with another kind
	// is not published.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=253
	Kind string `json:"kind"`
	// PodSelector selects the pods writing the stream.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=32
	PodSelector map[string]string `json:"podSelector"`
	// Container is the name of the container whose stdout and stderr carry
	// the stream.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Container string `json:"container"`
	// Types lists what the stream carries. Until records can split a
	// container, destinations receive the entire stream and therefore need to
	// accept every sensitive type it lists.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^([a-z0-9.-]+/)?[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`
	// +listType=set
	Types []string `json:"types"`
	// Format is how each record is encoded: JSON or Text.
	// +kubebuilder:validation:Required
	Format LogFormat `json:"format"`
	// MultilineStart is a regular expression (RE2) matching the first line
	// of a record, for Text records that span several lines. Empty means
	// one record per line. Only allowed with format Text.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	MultilineStart string `json:"multilineStart,omitempty"`
}

// LogFormat is how the records of a log stream are encoded.
//
// +kubebuilder:validation:Enum=JSON;Text
type LogFormat string

const (
	// LogFormatJSON means every line is one complete JSON object: a record
	// never spans lines.
	LogFormatJSON LogFormat = "JSON"
	// LogFormatText means plain-text records, one per line unless the
	// stream sets multilineStart.
	LogFormatText LogFormat = "Text"
)
