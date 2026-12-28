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

package contract

const (
	// VersionAnnotation carries a contract version. On the core CRDs and in
	// the core Chart.yaml it is the Version of that core, the top of its
	// window. On the objects of an extension that core interprets (Provider,
	// BackupClass, BackupStorageClass, MonitoringClass, Plugin) and in the
	// extension's Chart.yaml it is the stamp: the Version of the core the
	// extension was built against.
	VersionAnnotation = "openeverest.io/contract-version"

	// MinVersionAnnotation carries the MinVersion of a core, the bottom of its
	// window, on the core CRDs and in the core Chart.yaml.
	MinVersionAnnotation = "openeverest.io/min-contract-version"

	// UpgradableFromAnnotation lists, comma-separated, the core releases a
	// core can be upgraded from, on the core CRDs and in the core Chart.yaml.
	// It is empty when a release can only be installed fresh.
	UpgradableFromAnnotation = "openeverest.io/upgradable-from"

	// BackupImportNameLabel names, on each Backup a BackupImport creates, the
	// BackupImport, so core and the provider runtime find the Backups of an
	// import. Its value is the name of the BackupImport, 63 characters or
	// less.
	BackupImportNameLabel = "backup.openeverest.io/backup-import"

	// CoreVersionKey is the release version of core: a label on the core CRDs,
	// so it can be selected, and an annotation in the core Chart.yaml.
	CoreVersionKey = "openeverest.io/version"

	// SystemNamespaceAnnotation carries, on every core CRD, the namespace
	// core runs in. Core's controller writes it at startup, before its
	// controllers run, so extensions and clients find core wherever it is
	// installed. It is also the interlock that keeps a second core from
	// starting: on instances.core.openeverest.io, a controller writes it only
	// while it is absent, names its own namespace, or names one whose
	// controller no longer holds its leader-election Lease.
	SystemNamespaceAnnotation = "openeverest.io/system-namespace"

	// InfoConfigMap is the ConfigMap in which the core chart publishes how to
	// reach core, in the namespace SystemNamespaceAnnotation names. Every
	// authenticated identity can get it.
	InfoConfigMap = "openeverest-info"

	// InfoServerURLKey is the key of InfoConfigMap that holds the in-cluster
	// base URL of core's API server, such as
	// http://openeverest-server.openeverest-system.svc:8080.
	InfoServerURLKey = "serverURL"

	// CoreCRDLabel marks, with the value "true", the CRDs core serves.
	// make generate-chart writes it on every core CRD; the chart's upgrade
	// guards, the upgrade check and everestctl uninstall find the core CRDs
	// by it.
	CoreCRDLabel = "openeverest.io/crd"

	// AcknowledgeValuePath is the Helm value of an extension chart that lets
	// a user install it anyway. It names the core release on which the user
	// acknowledged the incompatibility, and the chart writes it on the
	// extension's objects as AcknowledgedAnnotation. Naming a release rather
	// than switching the check off lets AcknowledgementHolds expire it once
	// a core release changes the contract, so it never silently covers an
	// upgrade that changes what the user accepted.
	AcknowledgeValuePath = "compatibility.acknowledge.coreVersion"

	// AcknowledgedAnnotation carries, on the objects of an extension that
	// core interprets, the core release named by the extension chart's
	// AcknowledgeValuePath. Readers honour it while AcknowledgementHolds.
	AcknowledgedAnnotation = "openeverest.io/compatibility-acknowledged"

	// AcknowledgedExtensionsAnnotation carries, on every core CRD, the
	// acknowledgements the core chart publishes: comma-separated
	// <name>@<release> entries, where <name> is the name of the extension's
	// root object (its Provider, MonitoringClass or Plugin) and <release>
	// the core release it is acknowledged on. ParseAcknowledgedExtensions
	// reads it, and each entry is honoured while AcknowledgementHolds, like
	// AcknowledgedAnnotation. Publishing the list on the CRDs lets every
	// reader, an extension chart rendering included, see the same live list.
	AcknowledgedExtensionsAnnotation = "openeverest.io/acknowledged-extensions"

	// SwitchedAnnotation marks the system Namespace of a v1 installation
	// that openeverest-v1-to-v2 is moving to v2. Its value is the ID of the
	// migration. The migration's switch sets it before it installs core, and
	// its rollback removes it: while v1's CRDs still exist, core's render
	// time and run time guards against running next to v1 accept an
	// installation whose system Namespace carries it.
	SwitchedAnnotation = "migration.openeverest.io/switched"

	// IncompatiblePluginsAnnotation carries, on the
	// plugins.extensions.openeverest.io CRD, the core chart's policy for a
	// Plugin that is ExtensionTooOld: IncompatiblePluginsBlock or
	// IncompatiblePluginsContinue.
	IncompatiblePluginsAnnotation = "openeverest.io/incompatible-plugins"
)

// The record of the core release an installation runs, which the
// controller compares with its own release at startup, before it starts
// anything, and moves to its release once the upgrade is allowed. Only the
// controller writes it; Helm doesn't render it, so an upgrade doesn't
// overwrite it.
const (
	// ReleaseConfigMap is the name of the ConfigMap, in core's namespace,
	// that holds the record.
	ReleaseConfigMap = "openeverest-release"

	// ReleaseKey is the key of ReleaseConfigMap's data that holds the
	// release, a SemVer version without a "v" prefix, as CoreVersionKey
	// carries it.
	ReleaseKey = "release"
)

// Values of IncompatiblePluginsAnnotation. Only IncompatiblePluginsContinue
// changes what readers do: any other value, or none, leaves a Plugin that is
// ExtensionTooOld refused like every other extension object.
const (
	// IncompatiblePluginsBlock refuses a Plugin that is ExtensionTooOld
	// unless the incompatibility is acknowledged.
	IncompatiblePluginsBlock = "block"

	// IncompatiblePluginsContinue admits a Plugin that is ExtensionTooOld:
	// it stays installed but is not loaded, and the UI shows it as
	// incompatible. An admin can then upgrade core without waiting for every
	// plugin to catch up, and without uninstalling any.
	IncompatiblePluginsContinue = "continue"
)
