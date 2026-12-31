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

// Package common holds common constants used across Everest.
package common

import (
	"github.com/openeverest/openeverest/api/v2/contract"
)

const (
	// MySQLProductName holds the name of the product.
	MySQLProductName = "MySQL"
	// MySQLOperatorName holds operator name in k8s.
	MySQLOperatorName = "percona-xtradb-cluster-operator"

	// MongoDBProductName holds the name of the product.
	MongoDBProductName = "MongoDB"
	// MongoDBOperatorName holds operator name in k8s.
	MongoDBOperatorName = "percona-server-mongodb-operator"

	// PostgreSQLProductName holds the name of the product.
	PostgreSQLProductName = "PostgreSQL"
	// PostgreSQLOperatorName holds operator name in k8s.
	PostgreSQLOperatorName = "percona-postgresql-operator"

	// DefaultDBNamespaceName is the name of the default DB namespace during installation.
	DefaultDBNamespaceName = "everest"
	// MonitoringNamespace is the namespace the Helm chart creates for monitoring components.
	MonitoringNamespace = "everest-monitoring"
	// PerconaEverestDeploymentName is the name of the API server's Deployment.
	PerconaEverestDeploymentName = "openeverest-server"
	// PerconaEverestDeploymentNameLegacy stores the legacy name (> 1.4.0) of everest API Server deployment.
	// This is kept only for backward compatibility.
	PerconaEverestDeploymentNameLegacy = "percona-everest"
	// PerconaEverestCatalogName is the name of the Everest catalog source.
	PerconaEverestCatalogName = "everest-catalog"
	// PerconaEverestOperatorDeploymentName stores the name of everest operator deployment.
	// It is also v1's operator Deployment, in V1SystemNamespace, which
	// internal/upgrade looks for to refuse running next to v1.
	PerconaEverestOperatorDeploymentName = "everest-operator"
	// ControllerDeploymentName is the name of the controller's Deployment,
	// which owns its release record.
	ControllerDeploymentName = "openeverest-controller"
	// V1SystemNamespace is the namespace OpenEverest v1 runs in: its chart
	// always installs there. A v2 install migrated from v1 keeps it.
	V1SystemNamespace = "everest-system"
	// EverestContainerNameInDeployment is the name of the API server's container in its Deployment.
	EverestContainerNameInDeployment = "server"

	// EverestOperatorName holds the name for Everest operator.
	EverestOperatorName = "everest-operator"

	// EverestAccountsSecretName is the name of the secret that holds accounts.
	EverestAccountsSecretName = "openeverest-accounts"
	// EverestJWTSecretName is the name of the secret that holds JWT secret.
	EverestJWTSecretName = "openeverest-jwt"
	// EverestBlocklistSecretName is the name of the secret that holds JWT blocklist.
	EverestBlocklistSecretName = "openeverest-session-blocklist"
	// EverestAuthTokensSecretName is the name of the secret that holds the auth token registry
	EverestAuthTokensSecretName = "openeverest-auth-tokens"
	// EverestJWTPrivateKeyFile is the path to the JWT private key.
	EverestJWTPrivateKeyFile = "/etc/jwt/id_rsa"
	// EverestJWTPublicKeyFile is the path to the JWT public key.
	EverestJWTPublicKeyFile = "/etc/jwt/id_rsa.pub"

	// EverestRBACRolePrefix is the prefix for roles.
	EverestRBACRolePrefix = "role:"
	// EverestAdminUser is the name of the admin user.
	EverestAdminUser = "admin"
	// EverestAdminRole is the name of the admin role.
	EverestAdminRole = EverestRBACRolePrefix + "admin"
	// EverestAccountsFileName is the key used in the accounts Secret.
	EverestAccountsFileName = "users.yaml"
	// InitialAdminPasswordSecretName is the name of the Secret that holds the
	// initial password of the admin user, until it is changed.
	InitialAdminPasswordSecretName = "openeverest-initial-admin-password"
	// InitialAdminPasswordKey is the key of the password in that Secret.
	InitialAdminPasswordKey = "password"

	// EverestSettingsConfigMapName is the name of the settings ConfigMap.
	EverestSettingsConfigMapName = "openeverest-settings"
	// EverestRBACConfigMapName is the name of the RBAC ConfigMap.
	EverestRBACConfigMapName = "openeverest-rbac"
	// ManagedNamespaceLabel marks, with the value ManagedNamespaceValue, the
	// namespaces OpenEverest manages databases in.
	ManagedNamespaceLabel = "openeverest.io/managed-namespace"
	// ManagedNamespaceValue is the value of ManagedNamespaceLabel.
	ManagedNamespaceValue = "true"

	// ServerServiceLabel marks, with the value ServerServiceValue, a
	// Service of core's namespace that the controller keeps pointing at
	// the server: the Service of OpenEverest v1's server, which
	// openeverest-v1-to-v2 keeps under its v1 name, everest by default, so
	// that its address stays. No Helm release owns it, so no upgrade of the
	// core chart deletes it, and the controller never deletes it either.
	ServerServiceLabel = "migration.openeverest.io/server-service"
	// ServerServiceValue is the value of ServerServiceLabel.
	ServerServiceValue = "true"
	// ServerPort is the port the server listens on, over HTTPS when its
	// TLS is on.
	ServerPort = 8080
	// OriginLabel marks, with the value OriginV1, the system Namespace of
	// an installation openeverest-v1-to-v2 migrated from OpenEverest v1.
	// Only telemetry reads it, to report install_origin: no other code may
	// branch on it.
	OriginLabel = "migration.openeverest.io/origin"
	// OriginV1 is the value of OriginLabel.
	OriginV1 = "v1"
	// DatabaseClusterNameLabel is the label used to identify resources by DB cluster name.
	DatabaseClusterNameLabel = "clusterName"
	// InstanceNameLabel is the label used to identify resources by instance name.
	InstanceNameLabel = "instanceName"
	// BackupImportNameLabel is the label used to identify Backups by BackupImport name.
	BackupImportNameLabel = contract.BackupImportNameLabel
	// ForegroundDeletionFinalizer is the finalizer used to delete resources in foreground.
	ForegroundDeletionFinalizer = "foregroundDeletion"
	// UserCtxKey is the key used to store the user in the context.
	UserCtxKey = "user"
	// LocalClusterName is the name of the Kubernetes cluster this server serves.
	LocalClusterName = "main"

	// EverestAPIExtnResourceName is the name of the OpenAPI extension that
	// holds the name of the resource served by an API endpoint.
	EverestAPIExtnResourceName = "x-openeverest-resource-name"

	// OpenEverestManagedLabel marks a Secret or ConfigMap created through the OpenEverest API.
	// For a Secret it gates changing the data through the API, not whether the API shows it.
	OpenEverestManagedLabel = "openeverest.io/managed"
	// OpenEverestProviderLabel identifies the provider that defines a Secret or ConfigMap.
	OpenEverestProviderLabel = "openeverest.io/provider"
	// OpenEverestMonitoringClassLabel identifies the MonitoringClass that defines a Secret.
	OpenEverestMonitoringClassLabel = "openeverest.io/monitoring-class"
	// OpenEverestBackupStorageClassLabel identifies the BackupStorageClass that defines a Secret.
	OpenEverestBackupStorageClassLabel = "openeverest.io/backup-storage-class"
	// OpenEverestDefinitionLabel names the definition a Secret or ConfigMap follows within its
	// source. Providers read it too, so it is declared in the contract package.
	OpenEverestDefinitionLabel = contract.DefinitionLabel
	// OpenEverestCABundleDefinition is the definition of a CA bundle Secret, the one definition
	// core owns: the Secret carries no source label, holds its certificates under
	// OpenEverestCABundleKey, and every key holds PEM CA certificates.
	OpenEverestCABundleDefinition = "ca-bundle"
	// OpenEverestCABundleKey is the key every CA bundle Secret holds its certificates under, so
	// a reference to a labelled bundle never has to ask for the key.
	OpenEverestCABundleKey = "ca.crt"
	// OpenEverestInUseProtectionFinalizer is held by core on a Secret while an object uses it.
	OpenEverestInUseProtectionFinalizer = "openeverest.io/in-use-protection"
	// AttachedDestinationsAnnotation counts, on a Secret, the MonitoringDestinations that use it.
	// Core writes it; the secret-in-use admission policy refuses deleting the Secret while it is
	// not "0".
	AttachedDestinationsAnnotation = "monitoring.openeverest.io/attached-destinations"
	// AttachedStoragesAnnotation counts, on a Secret, the BackupStorages that use it, as
	// AttachedDestinationsAnnotation does for MonitoringDestinations.
	AttachedStoragesAnnotation = "backup.openeverest.io/attached-storages"

	// InstancePresetAnnotation is the annotation key for the InstancePreset that an Instance was created from.
	InstancePresetAnnotation = "openeverest.io/instance-preset"
	// ClusterInstancePresetAnnotation is the annotation key for the ClusterInstancePreset that an Instance was created from.
	ClusterInstancePresetAnnotation = "openeverest.io/cluster-instance-preset"
)

// InitialPasswordWarningMessage is the message that is shown to the user after the installation/upgrade,
// regarding insecure admin password.
const InitialPasswordWarningMessage = "Run the following command to get the initial admin password:\n\n" +
	"\topeneverest accounts initial-admin-password\n\n" +
	"NOTE: The initial password is stored in plain text in the Secret " + InitialAdminPasswordSecretName + " until it is changed." +
	" For security, change it immediately using the following command, which deletes that Secret:\n\n" +
	"\topeneverest accounts set-password --username admin"

// ServerSelectorLabels returns the labels the core chart's Services and
// PodDisruptionBudget select the server's pods by.
func ServerSelectorLabels() map[string]string {
	return map[string]string{"app.kubernetes.io/name": "openeverest", "app.kubernetes.io/component": "server"}
}
