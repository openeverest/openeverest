// everest
// Copyright (C) 2023 Percona LLC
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

// Package cli contains the logic for the CLI commands.
package cli

const (
	// global flags.

	// FlagKubeconfig is the name of the kubeconfig flag.
	FlagKubeconfig = "kubeconfig"
	// FlagVerbose is the name of the verbose flag.
	FlagVerbose = "verbose"
	// FlagOutput is the name of the -o/--output flag (json|yaml).
	FlagOutput = "output"

	// `install` flags.

	// FlagOperatorPostgresql represents the pg operator flag.
	FlagOperatorPostgresql = "operator.postgresql"
	// FlagOperatorXtraDBCluster represents the pxc operator flag.
	FlagOperatorXtraDBCluster = "operator.xtradb-cluster"
	// FlagOperatorMySQL represents the MySQL operator flag.
	FlagOperatorMySQL = "operator.mysql"
	// FlagOperatorMongoDB represents the psmdb operator flag.
	FlagOperatorMongoDB = "operator.mongodb"
	// FlagNamespaces represents the namespaces flag.
	FlagNamespaces = "namespaces"
	// FlagVersionMetadataURL represents the version service url flag.
	FlagVersionMetadataURL = "version-metadata-url"
	// FlagVersion represents the version flag.
	FlagVersion = "version"
	// FlagSkipWizard represents the flag to skip the installation wizard.
	FlagSkipWizard = "skip-wizard"
	// FlagSkipEnvDetection is the name of the skip env detection flag.
	FlagSkipEnvDetection = "skip-env-detection"
	// FlagDisableTelemetry disables telemetry.
	FlagDisableTelemetry = "disable-telemetry"
	// FlagInstallSystemNamespace is the name of the system-namespace flag for install.
	FlagInstallSystemNamespace = "system-namespace"
	// FlagInstallSkipDBNamespace is the name of the skip-db-namespace flag.
	FlagInstallSkipDBNamespace = "skip-db-namespace"

	// `namespaces` flags.

	// FlagTakeNamespaceOwnership is the name of the take-ownership flag.
	FlagTakeNamespaceOwnership = "take-ownership"
	// FlagKeepNamespace is the name of the keep-namespace flag.
	FlagKeepNamespace = "keep-namespace"
	// FlagNamespaceForce is the name of the force flag.
	FlagNamespaceForce = "force"
	// FlagNamespaceAll is the name of the all flag.
	FlagNamespaceAll = "all"

	// `upgrade` flags.

	// FlagUpgradeDryRun is the name of the dry-run flag.
	FlagUpgradeDryRun = "dry-run"
	// FlagUpgradeInCluster is the name of the in-cluster flag.
	FlagUpgradeInCluster = "in-cluster"
	// FlagUpgradeVersionToUpgrade is the name of the version flag.
	FlagUpgradeVersionToUpgrade = "version"

	// `accounts` flags.

	// FlagAccountsUsername is the name of the username flag.
	FlagAccountsUsername = "username"
	// FlagAccountsCreatePassword is the name of the password flag.
	FlagAccountsCreatePassword = "password"
	// FlagAccountsNewPassword is the name of the new-password flag.
	FlagAccountsNewPassword = "new-password"

	// `auth` flags

	// FlagAuthServer is the name of the server flag.
	FlagAuthServer = "server"
	// FlagAuthContextName is the name of the context-name flag.
	FlagAuthContextName = "context-name"

	// `instance` flags

	// FlagInstanceName is the name of the instance name flag.
	FlagInstanceName = "name"
	// FlagInstanceNamespace is the name of the namespace flag.
	FlagInstanceNamespace = "namespace"
	// FlagInstanceProvider is the name of the provider flag.
	FlagInstanceProvider = "provider"
	// FlagInstanceCluster is the name of the cluster flag.
	FlagInstanceCluster = "cluster"
	// FlagInstanceVersion is the name of the version flag.
	FlagInstanceVersion = "version"
	// FlagInstanceTopology is the name of the topology flag.
	FlagInstanceTopology = "topology"
	// FlagInstancePreset is the name of the namespace-scoped instance preset flag.
	FlagInstancePreset = "preset"
	// FlagInstanceClusterPreset is the name of the cluster-wide cluster instance preset flag.
	FlagInstanceClusterPreset = "clusterpreset"
	// FlagInstanceSet is the name of the repeatable set flag for component overrides.
	FlagInstanceSet = "set"
	// FlagInstanceFile is the name of the values file flag for component overrides.
	FlagInstanceFile = "file"
	// FlagInstanceContext overrides the active context for this command.
	FlagInstanceContext = "context"
	// FlagInstanceWatch enables continuous polling mode.
	FlagInstanceWatch = "watch"
	// FlagInstanceInterval sets the poll interval for --watch.
	FlagInstanceInterval = "interval"
	// FlagInstanceAllNamespaces lists instances across all namespaces.
	FlagInstanceAllNamespaces = "all-namespaces"
	// FlagInstanceWait blocks create until the instance is ready.
	FlagInstanceWait = "wait"
	// FlagInstanceTimeout bounds --wait; only valid together with --wait.
	FlagInstanceTimeout = "timeout"
	// FlagInstanceDeletionPolicy overrides the instance's deletion policy for this delete.
	FlagInstanceDeletionPolicy = "deletion-policy"
	// FlagInstanceIgnoreNotFound treats an already-deleted instance as success.
	FlagInstanceIgnoreNotFound = "ignore-not-found"
	// FlagInstanceDryRun previews create or update: "client" prints the request, "server" sends it with dryRun=All.
	FlagInstanceDryRun = "dry-run"

	// `preset` flags (namespace-scoped InstancePreset).

	// FlagPresetName is the name of the instance preset name flag.
	FlagPresetName = "name"
	// FlagPresetNamespace is the name of the namespace flag.
	FlagPresetNamespace = "namespace"
	// FlagPresetAllNamespaces lists instance presets across all namespaces.
	FlagPresetAllNamespaces = "all-namespaces"
	// FlagPresetCluster is the name of the cluster flag.
	FlagPresetCluster = "cluster"
	// FlagPresetContext overrides the active context for this command.
	FlagPresetContext = "context"
	// FlagPresetProvider filters list to presets of that provider.
	FlagPresetProvider = "provider"
	// FlagPresetFile is the path to an InstancePreset YAML/JSON manifest.
	FlagPresetFile = "file"
	// FlagPresetIgnoreNotFound treats an already-deleted preset as success.
	FlagPresetIgnoreNotFound = "ignore-not-found"

	// `cluster-preset` flags (cluster-scoped ClusterInstancePreset).

	// FlagClusterPresetName is the name of the cluster instance preset name flag.
	FlagClusterPresetName = "name"
	// FlagClusterPresetCluster is the name of the cluster flag.
	FlagClusterPresetCluster = "cluster"
	// FlagClusterPresetContext overrides the active context for this command.
	FlagClusterPresetContext = "context"
	// FlagClusterPresetProvider filters list to presets of that provider.
	FlagClusterPresetProvider = "provider"

	// shared flags.

	// FlagYes skips the confirmation prompt. Used by instance delete and uninstall.
	FlagYes = "yes"

	// `provider` flags.

	// FlagProviderName is the name of the provider name flag.
	FlagProviderName = "name"
	// FlagProviderCluster is the name of the cluster flag.
	FlagProviderCluster = "cluster"
	// FlagProviderContext overrides the active context for this command.
	FlagProviderContext = "context"

	// `backup` flags.

	// FlagBackupNamespace is the name of the namespace flag.
	FlagBackupNamespace = "namespace"
	// FlagBackupInstance is the name of the instance flag.
	FlagBackupInstance = "instance"
	// FlagBackupCluster is the name of the cluster flag.
	FlagBackupCluster = "cluster"
	// FlagBackupContext overrides the active context for this command.
	FlagBackupContext = "context"
	// FlagBackupClass is the name of the BackupClass flag.
	FlagBackupClass = "class"
	// FlagBackupStorage is the name of the BackupStorage flag.
	FlagBackupStorage = "storage"
	// FlagBackupVolumeSnapshot is the name of the volume snapshot backup flag.
	FlagBackupVolumeSnapshot = "volume-snapshot"
	// FlagBackupName is the name of the backup name flag.
	FlagBackupName = "name"
	// FlagBackupDeletionPolicy is the name of the deletion-policy flag.
	FlagBackupDeletionPolicy = "deletion-policy"
	// FlagBackupWait blocks until the backup reaches a terminal state (create)
	// or is fully removed (delete).
	FlagBackupWait = "wait"
	// FlagBackupTimeout bounds how long --wait blocks for.
	FlagBackupTimeout = "timeout"
	// FlagBackupIgnoreNotFound treats an already-deleted backup as success.
	FlagBackupIgnoreNotFound = "ignore-not-found"
	// FlagBackupForce overrides the in-flight (Pending/Running/Error/no
	// status yet) delete guard; orthogonal to --yes, never a synonym for it.
	FlagBackupForce = "force"

	// `restore` flags.

	// FlagRestoreNamespace is the name of the namespace flag.
	FlagRestoreNamespace = "namespace"
	// FlagRestoreInstance is the name of the instance flag.
	FlagRestoreInstance = "instance"
	// FlagRestoreCluster is the name of the cluster flag.
	FlagRestoreCluster = "cluster"
	// FlagRestoreContext overrides the active context for this command.
	FlagRestoreContext = "context"
	// FlagRestoreBackup is the name of the source Backup flag.
	FlagRestoreBackup = "backup"
	// FlagRestoreName is the name of the restore name flag.
	FlagRestoreName = "name"
	// FlagRestoreWait blocks until the restore reaches a terminal state (create)
	// or is fully removed (delete).
	FlagRestoreWait = "wait"
	// FlagRestoreTimeout bounds how long --wait blocks for.
	FlagRestoreTimeout = "timeout"
	// FlagRestoreIgnoreNotFound treats an already-deleted restore as success.
	FlagRestoreIgnoreNotFound = "ignore-not-found"
	// FlagRestoreForce overrides the in-flight (Pending/Running/no status yet)
	// delete guard; orthogonal to --yes, never a synonym for it.
	FlagRestoreForce = "force"

	// `backup-storage` flags.

	// FlagBackupStorageNamespace is the name of the namespace flag.
	FlagBackupStorageNamespace = "namespace"
	// FlagBackupStorageCluster is the name of the cluster flag.
	FlagBackupStorageCluster = "cluster"
	// FlagBackupStorageContext overrides the active context for this command.
	FlagBackupStorageContext = "context"
	// FlagBackupStorageAllNamespaces lists backup storages across all namespaces.
	FlagBackupStorageAllNamespaces = "all-namespaces"
	// FlagBackupStorageName is the name of the backup storage name flag.
	FlagBackupStorageName = "name"
	// FlagBackupStorageClass is the name of the BackupStorageClass flag (create)
	// and of the BackupStorageClass filter (list).
	FlagBackupStorageClass = "class"
	// FlagBackupStorageBackupClass filters list to the storages a BackupClass can write to.
	FlagBackupStorageBackupClass = "backup-class"
	// FlagBackupStorageBucket is the name of the bucket flag.
	FlagBackupStorageBucket = "bucket"
	// FlagBackupStoragePrefix is the name of the prefix flag.
	FlagBackupStoragePrefix = "prefix"
	// FlagBackupStorageParameter sets one spec.parameters entry as key=value.
	FlagBackupStorageParameter = "parameter"
	// FlagBackupStorageRegion sets the s3 region parameter.
	FlagBackupStorageRegion = "region"
	// FlagBackupStorageEndpointURL sets the s3 endpointURL parameter.
	FlagBackupStorageEndpointURL = "endpoint-url"
	// FlagBackupStorageForcePathStyle sets the s3 forcePathStyle parameter.
	FlagBackupStorageForcePathStyle = "force-path-style"
	// FlagBackupStorageImplementation sets the s3 implementation parameter.
	FlagBackupStorageImplementation = "implementation"
	// FlagBackupStorageAuthMode is the name of the authentication mode flag.
	FlagBackupStorageAuthMode = "auth-mode"
	// FlagBackupStorageCredentialsSecret is the name of an existing credentials Secret.
	FlagBackupStorageCredentialsSecret = "credentials-secret"
	// FlagBackupStorageCredentialsFile is a KEY=VALUE file the credentials Secret is created from.
	FlagBackupStorageCredentialsFile = "credentials-file"
	// FlagBackupStorageCAFile is a PEM file the CA bundle Secret is created from.
	FlagBackupStorageCAFile = "ca-file"
	// FlagBackupStorageCASecret is an existing Secret holding the CA bundle, as NAME[:KEY].
	FlagBackupStorageCASecret = "ca-secret"
	// FlagBackupStorageInsecureSkipTLSVerify disables verification of the server certificate.
	FlagBackupStorageInsecureSkipTLSVerify = "insecure-skip-tls-verify"
	// FlagBackupStorageWait blocks delete until the backup storage is fully removed.
	FlagBackupStorageWait = "wait"
	// FlagBackupStorageTimeout bounds --wait; only valid together with --wait.
	FlagBackupStorageTimeout = "timeout"
	// FlagBackupStorageIgnoreNotFound treats an already-deleted backup storage as success.
	FlagBackupStorageIgnoreNotFound = "ignore-not-found"
	// FlagBackupStorageDryRun previews create, update or delete: "client" prints the request, "server" sends it with dryRun=All.
	FlagBackupStorageDryRun = "dry-run"

	// `backup-class` flags.

	// FlagBackupClassName is the name of the backup class name flag.
	FlagBackupClassName = "name"
	// FlagBackupClassCluster is the name of the cluster flag.
	FlagBackupClassCluster = "cluster"
	// FlagBackupClassContext overrides the active context for this command.
	FlagBackupClassContext = "context"

	// settings flags.

	// FlagOIDCIssuerURL is the name of the issuer-url flag.
	FlagOIDCIssuerURL = "issuer-url"
	// FlagOIDCClientID is the name of the client-id flag.
	FlagOIDCClientID = "client-id"
	// FlagOIDCScopes is the name of the scope flag.
	FlagOIDCScopes = "scopes"
	// FlagRBACPolicyFile is the name of the policy-file flag.
	FlagRBACPolicyFile = "policy-file"
)
