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

package v1

import (
	"regexp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	common "github.com/openeverest/openeverest/api/v2/common/v1"
)

// PluginNamePattern is the canonical plugin name of spec 003 §7.1: a
// lowercase letter, then at most 62 lowercase letters, digits and hyphens.
// The name is part of the plugin's proxy routes
// (/v1/clusters/<cluster>/plugins/<name>/...), of the subject of its tokens
// and of its RBAC objects. The XValidation rule on Plugin spells the same
// pattern and must stay identical to it.
const PluginNamePattern = `^[a-z][a-z0-9-]{0,62}$`

var pluginNameRegexp = regexp.MustCompile(PluginNamePattern)

// IsValidPluginName reports whether name is a canonical plugin name. The
// API server checks it wherever it derives a route, a token subject or an
// RBAC object from a name, so a Plugin stored before the CRD enforced the
// pattern is never served.
func IsValidPluginName(name string) bool {
	return pluginNameRegexp.MatchString(name)
}

// PluginSpec defines the desired state of Plugin
type PluginSpec struct {
	// DisplayName is the human-readable name shown in the UI sidebar.
	// +kubebuilder:validation:MaxLength=63
	// +required
	DisplayName string `json:"displayName"`

	// Description is a short human-readable description of what the plugin does.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Description string `json:"description,omitempty"`

	// Version is the SemVer 2.0 version of the plugin (e.g. "1.2.0"), without
	// a "v" prefix.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`
	Version string `json:"version,omitempty"`

	// Vendor is the name of the plugin author or organisation.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Vendor string `json:"vendor,omitempty"`

	// Icon is the path of the plugin's icon image on its backend (e.g.
	// "/icon.png"). The plugin proxy serves it under
	// /v1/clusters/<cluster>/plugins/<name>/ without authentication, as a
	// declared asset. URLs of other servers are not accepted. Prefer
	// IconData, which needs no request to the backend.
	//
	// The pattern accepts a relative or absolute path of non-empty segments
	// of unreserved URL characters, without "." or ".." segments: a segment
	// is up to two dots and then a character other than a dot, or three
	// dots or more. It has no scheme, host, query, fragment or escapes, so
	// it always names a file of this plugin.
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^/?(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*)(/(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*))*$`
	// +optional
	Icon string `json:"icon,omitempty"`

	// IconData is the plugin's icon, inlined as a PNG or WebP data URL.
	// +optional
	IconData common.IconData `json:"iconData,omitempty"`

	// CompatibleHostVersions is a SemVer range expression specifying which
	// OpenEverest host versions this plugin supports (e.g. ">=2.0.0 <3.0.0").
	// This is the API-compatibility gate: it guards the host application version,
	// which bumps for backend reasons unrelated to the UI runtime.
	//
	// The range is one or more alternatives separated by "||", each one or
	// more comparators separated by spaces, and a comparator an optional
	// operator (>=, <=, >, <, =, ^ or ~) followed by a full SemVer 2.0
	// version without a "v" prefix. Partial versions, "x" wildcards and
	// hyphen ranges are not accepted.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^((>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?( +(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)*( *\|\| *(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?( +(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)*)*)?$`
	CompatibleHostVersions string `json:"compatibleHostVersions,omitempty"`

	// CompatibleUIContractVersions is a SemVer range expression specifying which
	// UI-contract versions this plugin's frontend supports (e.g. "^18.0.0"). The
	// UI contract is the shared React major — the only runtime a bundled-MUI
	// plugin shares with the host (see issue #2661) — so this is checked
	// separately from CompatibleHostVersions at load time. It follows the
	// syntax of CompatibleHostVersions.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^((>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?( +(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)*( *\|\| *(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?( +(>=|<=|>|<|=|\^|~)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)*)*)?$`
	CompatibleUIContractVersions string `json:"compatibleUiContractVersions,omitempty"`

	// Frontend defines the optional frontend contribution of the plugin.
	// +optional
	Frontend *PluginFrontend `json:"frontend,omitempty"`

	// Backend defines the optional backend contribution of the plugin.
	// +optional
	Backend *PluginBackend `json:"backend,omitempty"`

	// State controls whether the plugin is active. A Disabled plugin is
	// not returned by the list endpoint, its proxy routes are inactive and
	// it is issued no API tokens. More states may be added, so a client
	// that meets one it does not know treats the plugin as not Enabled.
	// +optional
	// +kubebuilder:default=Enabled
	State PluginState `json:"state,omitempty"`

	// Access declares what the plugin may do through the OpenEverest API.
	// +optional
	Access *PluginAccess `json:"access,omitempty"`
}

// PluginState says whether a Plugin is active.
//
// +kubebuilder:validation:Enum=Enabled;Disabled
type PluginState string

const (
	// PluginStateEnabled makes the plugin active. It is the default.
	PluginStateEnabled PluginState = "Enabled"
	// PluginStateDisabled turns the plugin off without uninstalling it.
	PluginStateDisabled PluginState = "Disabled"
)

// IsEnabled reports whether the plugin is active: its state is Enabled, or
// unset, which the CRD defaults to Enabled. A state this code does not know
// is not Enabled.
func (s *PluginSpec) IsEnabled() bool {
	return s.State == "" || s.State == PluginStateEnabled
}

// PluginFrontend defines the frontend contribution of a plugin.
type PluginFrontend struct {
	// BundlePath is the path on the backend that serves the plugin's
	// frontend ESM bundle (e.g. "/main.js"). The Everest server exposes
	// this as /v1/plugins/<name>/<bundlePath> for the UI to import().
	// It is an absolute path of non-empty segments of unreserved URL
	// characters, without "." or ".." segments, query or fragment, by the
	// segment rule of PluginSpec.Icon.
	// +optional
	// +kubebuilder:default="/main.js"
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^(/(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*))+$`
	BundlePath string `json:"bundlePath,omitempty"`

	// BundleIntegrity is an optional Subresource Integrity hash for verifying
	// the bundle: one SHA-256, SHA-384 or SHA-512 digest in base64, prefixed
	// with its algorithm and a hyphen (e.g. "sha384-" and the digest).
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^(sha256|sha384|sha512)-[A-Za-z0-9+/]+={0,2}$`
	BundleIntegrity string `json:"bundleIntegrity,omitempty"`

	// ExtensionPoints declares the UI extension points this plugin fills.
	// This enables the host to show/hide contributions before loading the bundle
	// and enables RBAC-based filtering. The list is replaced as a whole: its
	// entries have no natural key, and the plugin's chart owns it.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	ExtensionPoints []PluginExtensionPoint `json:"extensionPoints,omitempty"`
}

// PluginExtensionPoint declares a single UI extension point contribution.
//
// +kubebuilder:validation:XValidation:rule="self.type != 'providerCatalog' || !has(self.path) || self.path.startsWith('/')",message="a providerCatalog path must start with /"
type PluginExtensionPoint struct {
	// Type is the kind of extension point: one the UI implements. Types may
	// be added, so a client ignores an extension point whose type it does
	// not know.
	//
	// "providerCatalog" is only declared here, never registered by the
	// bundle: it names a page of the plugin listing providers that aren't
	// installed yet, and the UI links to it, using Label and Path, without
	// loading the plugin, e.g. when no provider is installed. A catalog of
	// anything else would be a type of its own.
	// +required
	// +kubebuilder:validation:Enum=route;sidebarItem;clusterDetailTab;clusterAction;clusterCard;globalDashboardWidget;settingsPanel;instanceCreateFormSection;instanceEditFormSection;providerCatalog
	// +kubebuilder:validation:MaxLength=63
	Type string `json:"type"`

	// Label is the human-readable label displayed for this contribution.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Label string `json:"label,omitempty"`

	// Path is an optional sub-path (used by "route", tab-type and
	// "providerCatalog" extension points): an absolute route (e.g.
	// "/my-plugin") or a relative slug (e.g. "inspector" for a
	// clusterDetailTab), with the segment rule of PluginSpec.Icon. For
	// "providerCatalog" it is relative to the plugin's page, starts with "/"
	// and does not repeat the plugin's name: "/providers" links to
	// /plugins/<name>/providers, and no path links to the plugin's page.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^/?(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*)(/(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*))*$`
	Path string `json:"path,omitempty"`

	// Icon is the path of an image on the plugin's backend shown with the
	// contribution (e.g. "/icon.png" for a "sidebarItem"). It is served
	// like PluginSpec.Icon, as a declared asset of the plugin proxy, and
	// follows the same rules.
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern=`^/?(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*)(/(\.{0,2}[A-Za-z0-9_~@+-][A-Za-z0-9._~@+-]*|\.{3,}[A-Za-z0-9._~@+-]*))*$`
	// +optional
	Icon string `json:"icon,omitempty"`

	// Providers is an optional list of Provider names this extension point
	// applies to. Values match spec.providerRef.name on the Instance CR, e.g.
	// "percona-postgresql", "percona-server-mongodb",
	// "percona-xtradb-cluster". A Provider is named after its bare engine,
	// without the provider- prefix of its repository and chart.
	// When omitted or empty, the extension point is shown for all providers.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	Providers []string `json:"providers,omitempty"`
}

// PluginBackend defines the backend contribution of a plugin. It is a union
// of the ways to reach the backend: exactly one member is set. Members may be
// added, so a client switches on which member is set and treats a backend
// with none it knows as one it cannot reach.
//
// +kubebuilder:validation:XValidation:rule="[has(self.serviceRef), has(self.externalUrl)].exists_one(x, x)",message="exactly one of serviceRef or externalUrl is required"
type PluginBackend struct {
	// ServiceRef references an in-cluster Kubernetes Service.
	// The Everest server resolves it to http://<name>.<namespace>.svc:<port>
	// and reverse-proxies /v1/plugins/<pluginName>/* to that address.
	// +optional
	ServiceRef *PluginBackendServiceRef `json:"serviceRef,omitempty"`

	// ExternalURL is the HTTPS base URL of an externally hosted backend
	// (e.g. "https://sql-explorer.example.com"). Mutually exclusive with
	// ServiceRef. It must be https, as the proxy forwards a delegated user
	// token to the backend, and must not carry user info.
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https://[^/?#@]+([/?#].*)?$`
	// +kubebuilder:validation:XValidation:rule="isURL(self)",message="externalUrl must be a valid URL"
	// +optional
	ExternalURL string `json:"externalUrl,omitempty"`
}

// PluginBackendServiceRef points to a port of an in-cluster Kubernetes
// Service. It has the shape of common.NamespacedObjectRef plus the port,
// with the Service name rule (an RFC 1035 label) for name.
//
// +structType=atomic
type PluginBackendServiceRef struct {
	// Namespace of the Service.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Namespace string `json:"namespace"`
	// Name of the Service.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// Port is the service port number.
	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
}

// PluginAccess declares the plugin's OpenEverest API access.
type PluginAccess struct {
	// Delegated declares what the plugin backend may do with a delegated user
	// token. A request is allowed only if these permissions and the user's
	// RBAC policy both allow it.
	// +optional
	Delegated *PluginDelegatedAccess `json:"delegated,omitempty"`

	// Workload declares the plugin's own autonomous identity, for an
	// in-cluster daemon that calls the API with no user behind it. Without
	// it, the plugin has no identity of its own. A workload request is
	// allowed only what these permissions declare within a fixed read-only
	// ceiling, whatever the RBAC policy holds. The two declarations never
	// grant each other's access.
	// +optional
	Workload *PluginWorkloadAccess `json:"workload,omitempty"`
}

// PluginWorkloadAccess declares a plugin's autonomous workload identity.
type PluginWorkloadAccess struct {
	// ServiceAccountRef names the Kubernetes ServiceAccount the plugin's
	// daemon runs as. Its pod-bound, projected tokens are exchanged for
	// API tokens of this plugin. It is independent of the backend: a daemon
	// need not expose a Service. A ServiceAccount may identify at most one
	// enabled Plugin.
	// +required
	ServiceAccountRef common.NamespacedObjectRef `json:"serviceAccountRef"`

	// Permissions are exact RBAC action and resource pairs. Only read and
	// read-events on resources that hold no credentials are ever allowed,
	// and read on platform-events also needs an explicit policy grant to
	// the plugin.
	// +listType=map
	// +listMapKey=verb
	// +listMapKey=resource
	// +kubebuilder:validation:MaxItems=64
	// +optional
	Permissions []PluginPermission `json:"permissions,omitempty"`
}

// PluginDelegatedAccess declares a plugin's delegated user permissions.
type PluginDelegatedAccess struct {
	// Permissions are exact RBAC action and resource pairs.
	// +listType=map
	// +listMapKey=verb
	// +listMapKey=resource
	// +kubebuilder:validation:MaxItems=64
	// +optional
	Permissions []PluginPermission `json:"permissions,omitempty"`
}

// PluginPermission declares a single permission the plugin requires.
type PluginPermission struct {
	// Verb is the exact RBAC action.
	// +required
	// +kubebuilder:validation:Enum=read;create;update;delete;use;create-from-preset;read-connection;read-events
	Verb string `json:"verb"`

	// Resource is the exact OpenEverest RBAC resource (e.g. "instances").
	// +required
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=63
	Resource string `json:"resource"`
}

// PluginStatus defines the observed state of Plugin.
type PluginStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=plg,categories=openeverest
// +kubebuilder:printcolumn:name="Display Name",type="string",JSONPath=".spec.displayName"
// +kubebuilder:printcolumn:name="Version",type="string",JSONPath=".spec.version"
// +kubebuilder:printcolumn:name="State",type="string",JSONPath=".spec.state"
// +kubebuilder:printcolumn:name="Service",type="string",JSONPath=".spec.backend.serviceRef.name"
// +kubebuilder:printcolumn:name="Backend URL",type="string",JSONPath=".spec.backend.externalUrl"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z][a-z0-9-]{0,62}$')",message="a Plugin name must be a lowercase letter followed by at most 62 lowercase letters, digits and hyphens"

// Plugin is the Schema for the plugins API. It registers an external plugin
// with the Everest platform, enabling its UI bundle to be loaded dynamically
// and its backend to be reverse-proxied through the Everest server. Its name
// matches PluginNamePattern.
type Plugin struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec PluginSpec `json:"spec"`
	// +optional
	Status PluginStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// PluginList contains a list of Plugin
type PluginList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Plugin `json:"items"`
}

func init() {
	objectTypes = append(objectTypes, new(Plugin), new(PluginList))
}
