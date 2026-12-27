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

// Package controller is the API of the provider runtime: the interfaces a
// provider implements and the Context it renders an Instance with.
package controller

// Implement the Provider interface to create a provider.
// Embed BaseProvider for default implementations.

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// ProviderInterface defines the interface for a database provider.
type ProviderInterface interface {
	// Name returns the unique identifier for this provider (e.g., "psmdb", "postgresql").
	Name() string

	// Types returns the scheme builder for registering provider-specific CRDs.
	Types() func(*runtime.Scheme) error

	// Validate checks the Instance alone, without reading the cluster. The
	// runtime calls it before every Sync, once the Instance matches the
	// topologies, components, versions and schemas its Provider declares.
	Validate(in ValidationInput) ValidationResult

	// Sync ensures all required resources exist and are configured. Return
	// WaitFor to be called again later: the Instance then reads as in
	// progress, with the reason as its message. Any other error is retried
	// with backoff and reported as a problem once Sync or Status has kept
	// failing for a minute.
	Sync(c *Context) error

	// Status reports what the provider observes about the engine: whether it
	// runs what the Instance asks for, whether clients can connect, and the
	// operations and problems in progress. The runtime derives the
	// Instance's phase, conditions and status word from it.
	Status(c *Context) (Status, error)

	// Cleanup handles deletion (called when deletion timestamp is set).
	// Return WaitFor while something is still being deleted: the reason is
	// shown as what the deletion waits for.
	Cleanup(c *Context) error
}

// ValidationInput is everything Validate may read.
type ValidationInput struct {
	// Instance is the Instance as written by the user, before the runtime
	// resolves its version bundle.
	Instance *corev1alpha1.Instance
	// Old is the previous Instance on an update at admission, and nil
	// otherwise, so rules about transitions return nothing when it is nil.
	Old *corev1alpha1.Instance
	// Provider is the Provider the Instance names.
	Provider *corev1alpha1.Provider
}

// ValidationResult is what Validate returns. Errors carry Instance field
// paths, for example spec.components[configServer].replicas.
type ValidationResult struct {
	Errors   field.ErrorList
	Warnings []string
}

// ReferenceValidator is an optional interface for rules about the contents of
// other objects, such as the keys of the user Secret or the origin of the
// source Backup. The runtime calls ValidateReferences after Validate passes and
// before Sync. Whether a referent exists is checked by the runtime, not here.
//
// Errors carry the path of the Instance field that names the object, for
// example spec.userSecretRef.name, and are reported with reason
// InvalidReference. err is for a check that could not run, such as a failed
// read; it is retried with backoff.
type ReferenceValidator interface {
	ValidateReferences(c *Context) (errs field.ErrorList, err error)
}

// =============================================================================
// WATCH CONFIGURATION (Optional interface for advanced watch configuration)
// =============================================================================

// WatchConfig defines configuration for watching a Kubernetes resource type.
// It provides control over which resources trigger reconciliation and how events are handled.
type WatchConfig struct {
	// Object is the resource type to watch (e.g., &corev1.Secret{}, &v2alpha1.BackupJob{})
	Object client.Object

	// Owned indicates if this resource is owned by the DataStore (has owner reference).
	// If true, uses Owns() which sets up automatic cleanup and owner-reference-based filtering.
	// If false, uses Watches() which requires a custom Handler.
	Owned bool

	// Handler defines how events on this resource map to DataStore reconciliation requests.
	// Only used when Owned=false. Common patterns:
	//   - handler.EnqueueRequestForObject{} - reconcile the object itself
	//   - handler.EnqueueRequestsFromMapFunc - custom mapping logic
	// If nil and Owned=false, uses EnqueueRequestForObject (not typically useful for external resources).
	Handler handler.EventHandler

	// Predicates filter which events trigger reconciliation.
	// Common predicates:
	//   - predicate.GenerationChangedPredicate{} - only spec changes
	//   - predicate.ResourceVersionChangedPredicate{} - any changes including status
	//   - Custom predicates for fine-grained control
	// If empty, all events trigger reconciliation.
	Predicates []predicate.Predicate

	// WatchOptions provides additional watch configuration (rarely needed).
	// Can be used for things like OnlyMetadata watches for performance.
	WatchOptions []builder.WatchesOption
}

// WatchProvider is an optional interface that providers can implement
// to configure watched resources.
//
// This enables:
//   - Watching owned resources with predicates
//   - Watching external resources (e.g., BackupStorage, Secrets)
//   - Custom event handlers for mapping resource changes to DataStore reconciliations
//   - Fine-grained predicate control for filtering events
//
// Example implementation:
//
//	func (p *PSMDBProvider) Watches() []controller.WatchConfig {
//	    return []controller.WatchConfig{
//	        // Watch owned PSMDB resources with generation-changed predicate
//	        controller.WatchOwned(&psmdbv1.PerconaServerMongoDB{},
//	            predicate.GenerationChangedPredicate{}),
//
//	        // Watch BackupJob resources and trigger reconciliation for referenced DataStores
//	        controller.WatchExternal(&v2alpha1.BackupJob{},
//	            handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
//	                backupJob := obj.(*v2alpha1.BackupJob)
//	                if backupJob.Spec.SourceClusterName == nil {
//	                    return nil
//	                }
//	                return []reconcile.Request{{
//	                    NamespacedName: types.NamespacedName{
//	                        Name:      *backupJob.Spec.SourceClusterName,
//	                        Namespace: obj.GetNamespace(),
//	                    },
//	                }}
//	            }),
//	            predicate.ResourceVersionChangedPredicate{}),
//	    }
//	}
type WatchProvider interface {
	// Watches returns the list of watch configurations for this provider.
	// This replaces OwnedTypes() when implemented - the controller will not call OwnedTypes().
	Watches() []WatchConfig
}

// WatchOwned creates a WatchConfig for an owned resource type.
// Owned resources have owner references set by the provider and are automatically cleaned up
// when the DataStore is deleted.
//
// Example:
//
//	WatchOwned(&psmdbv1.PerconaServerMongoDB{}, predicate.GenerationChangedPredicate{})
func WatchOwned(obj client.Object, predicates ...predicate.Predicate) WatchConfig {
	return WatchConfig{
		Object:     obj,
		Owned:      true,
		Predicates: predicates,
	}
}

// WatchExternal creates a WatchConfig for an external (non-owned) resource type.
// External resources require a custom handler to map events to DataStore reconciliations.
//
// Example:
//
//	WatchExternal(&corev1.Secret{},
//	    handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
//	        // Map secret changes to DataStore reconciliations
//	        return []reconcile.Request{...}
//	    }),
//	    predicate.GenerationChangedPredicate{})
func WatchExternal(obj client.Object, handler handler.EventHandler, predicates ...predicate.Predicate) WatchConfig {
	return WatchConfig{
		Object:     obj,
		Owned:      false,
		Handler:    handler,
		Predicates: predicates,
	}
}

// WatchWithHandler creates a WatchConfig with full control over the handler and predicates.
// Use this for advanced scenarios where you need complete control.
func WatchWithHandler(obj client.Object, owned bool, handler handler.EventHandler, predicates ...predicate.Predicate) WatchConfig {
	return WatchConfig{
		Object:     obj,
		Owned:      owned,
		Handler:    handler,
		Predicates: predicates,
	}
}

// Re-exported predicate types for convenience
var (
	// GenerationChangedPredicate only triggers on spec changes (not status updates)
	GenerationChangedPredicate = predicate.GenerationChangedPredicate{}

	// ResourceVersionChangedPredicate triggers on any changes including status
	ResourceVersionChangedPredicate = predicate.ResourceVersionChangedPredicate{}
)

// =============================================================================
// FIELD INDEX CONFIGURATION (Optional interface for efficient querying)
// =============================================================================

// FieldIndex defines a field index for efficient querying of Kubernetes resources.
// Field indexes allow you to quickly find objects based on specific field values,
// which is necessary when using FieldSelector in List operations.
type FieldIndex struct {
	// Object is the resource type to index (e.g., &v2alpha1.BackupJob{})
	Object client.Object

	// FieldPath is the field to index using dot notation.
	// Examples: ".spec.sourceClusterName", ".spec.backupStorageName"
	FieldPath string

	// Extractor returns the values to index for a given object.
	// It should return nil or empty slice if the field is not set.
	// Example:
	//   func(obj client.Object) []string {
	//       if bj, ok := obj.(*v2alpha1.BackupJob); ok && bj.Spec.SourceClusterName != "" {
	//           return []string{bj.Spec.SourceClusterName}
	//       }
	//       return nil
	//   }
	Extractor func(client.Object) []string
}

// FieldIndexProvider is an optional interface that providers can implement
// to declare field indexes for efficient querying of related resources.
//
// Field indexes are required when you need to find objects based on field values
// using FieldSelector in List operations. This is commonly needed when watching
// external resources and querying for objects that reference the DataStore.
//
// Example implementation:
//
//	func (p *PSMDBProvider) FieldIndexes() []controller.FieldIndex {
//	    return []controller.FieldIndex{
//	        {
//	            Object:    &v2alpha1.BackupJob{},
//	            FieldPath: ".spec.sourceClusterName",
//	            Extractor: func(obj client.Object) []string {
//	                if bj, ok := obj.(*v2alpha1.BackupJob); ok && bj.Spec.SourceClusterName != "" {
//	                    return []string{bj.Spec.SourceClusterName}
//	                }
//	                return nil
//	            },
//	        },
//	    }
//	}
type FieldIndexProvider interface {
	// FieldIndexes returns the list of field indexes to create for this provider.
	FieldIndexes() []FieldIndex
}

// =============================================================================
// BACKUP PROVIDER (Optional interface for ProviderManaged backup classes)
// =============================================================================

// BackupProvider is an optional interface that providers can implement to
// participate in the backup/restore lifecycle for ProviderManaged BackupClass
// resources (operator-native backup tooling such as PBM, pgBackRest, or Barman).
//
// When a provider implements this interface the runtime automatically:
//   - Registers field indexes on backup.spec.instanceName and
//     restore.spec.instanceName so the provider can list backups/restores for
//     a given Instance efficiently.
//   - Starts ancillary reconcilers for Backup and Restore CRs that dispatch to
//     SyncBackup/SyncRestore when the resolved BackupClass names this
//     provider in spec.providerManaged.providerRef. Backups and Restores of
//     classes executed by anyone else are ignored, never rejected.
//
// All methods receive the same *Context handle as ProviderInterface; helpers
// such as Context.BackupStorage, Context.BackupClass and
// Context.BackupsForInstance are available for resolving related resources.
type BackupProvider interface {
	// SyncBackup reconciles a single Backup CR whose BackupClass uses
	// executionMode "ProviderManaged". The provider creates or updates the
	// operator-native backup resource and reports its observed state. The
	// returned BackupExecutionStatus is reflected onto the Backup CR by the
	// runtime.
	SyncBackup(c *Context, backup *backupv1alpha1.Backup) (BackupExecutionStatus, error)

	// SyncRestore reconciles a single Restore CR whose BackupClass uses
	// executionMode "ProviderManaged".
	SyncRestore(c *Context, restore *backupv1alpha1.Restore) (RestoreExecutionStatus, error)

	// CleanupBackup is invoked when a Backup CR is being deleted. Implementations
	// must delete any operator-native resources they created and return true once
	// cleanup is complete (which allows the runtime to remove its finalizer).
	CleanupBackup(c *Context, backup *backupv1alpha1.Backup) (done bool, err error)

	// CleanupRestore mirrors CleanupBackup for Restore CRs. Most providers can
	// return (true, nil) since restores are typically run-to-completion.
	CleanupRestore(c *Context, restore *backupv1alpha1.Restore) (done bool, err error)
}

// BackupWatcher is an optional interface a BackupProvider may implement to
// register additional watch sources on the runtime's Backup reconciler.
//
// The typical use case is watching the operator-native backup CR (e.g.
// PerconaServerMongoDBBackup) so status changes route directly to the owning
// Backup CR via owner-reference based enqueue, rather than fanning out via
// the parent Instance. SyncBackup must set a controller reference from the
// Backup CR to the operator backup CR for owner-based enqueue (WatchOwned)
// to work.
type BackupWatcher interface {
	// BackupWatches returns watch configurations to attach to the runtime's
	// Backup reconciler. Each entry is wired the same way as WatchProvider.Watches:
	// Owned=true uses Owns(), Owned=false uses Watches() with the supplied handler.
	BackupWatches() []WatchConfig
}

// RestoreWatcher is the Restore counterpart of BackupWatcher.
type RestoreWatcher interface {
	RestoreWatches() []WatchConfig
}

// InstanceBackupStatusReporter is an optional interface a BackupProvider may
// implement to report per-storage backup observability data that the runtime
// writes to instance.status.backup after every successful Sync.
//
// The canonical use case is surfacing the latest restorable time for
// PITR-enabled storages: the provider aggregates the engine's recovery-window
// information (e.g. PerconaServerMongoDBBackup.status.latestRestorableTime)
// per logical storage name declared in instance.spec.backup.storages.
//
// Returning an empty slice (or nil) clears instance.status.backup. Errors are
// logged by the runtime but never fail the reconcile: this is observability
// data and the engine itself is healthy.
//
// Core also enforces the point-in-time recovery window reported here: it
// refuses to create a Restore outside it, or while it is Unavailable.
type InstanceBackupStatusReporter interface {
	// BackupStorageStatuses returns the per-storage backup status entries to
	// publish on instance.status.backup.storages.
	BackupStorageStatuses(c *Context) ([]corev1alpha1.InstanceBackupStorageStatus, error)
}

// BackupMirror is an optional interface that providers implement to mirror
// operator-emitted backup CRs (typically produced by the wrapped operator's own
// scheduler, e.g. PSMDB BackupTask, pgBackRest cron, Barman scheduler) into
// first-class Backup CRs. This makes operator-scheduled backups visible via
// `kubectl get backups` and lets the runtime drive their lifecycle the same
// way as on-demand backups.
//
// Provider devs only need to answer two questions:
//   - Which operator type should be watched? (OperatorBackupType)
//   - Given an operator object, what Backup CR should exist for it, if any?
//     (Mirror; return nil to skip)
//
// The runtime owns all controller-runtime wiring (watch, reconcile loop,
// idempotent create, conflict handling). Mirror is invoked once per operator
// event; the runtime treats AlreadyExists as success, so subsequent calls
// for the same operator object are safe no-ops once the Backup CR has been
// adopted by SyncBackup.
type BackupMirror interface {
	// OperatorBackupType returns a typed empty instance of the operator CR to
	// watch (e.g. &psmdbv1.PerconaServerMongoDBBackup{}).
	OperatorBackupType() client.Object

	// Mirror returns the Backup CR to create for operatorBackup, or nil to
	// skip. The provider may return errors only for unexpected failures;
	// "this operator object should not be mirrored" must be expressed by
	// returning (nil, nil).
	Mirror(ctx context.Context, c client.Client, operatorBackup client.Object) (*backupv1alpha1.Backup, error)
}

// BackupPathStyleProvider is an optional interface a provider implements
// when its engine cannot write backups under the nested path the runtime
// assigns to each storage entry,
// <prefix>/backups/<namespace>/<instance>/<instance-uid>/<storage>. The
// runtime then lays every backup path out in the returned style
// (backupv1alpha1.BackupPathFlat: one folder at the root of the bucket, the
// nested path with every "/" replaced by "_", for engines such as Medusa
// that refuse a prefix containing "/"): ResolvedBackupStorage.Path, the
// location it records in Instance.status.backup.storages, the
// BackupStorageLocationChanged check, Backup.status.path, and
// Context.BackupLocation. A location the runtime recorded in the nested
// layout before the provider declared the flat one is read as its flat
// form, so declaring it is not a location change. An import lists the keys
// under backupv1alpha1.BackupKeyPrefix of the same style. Providers that do
// not implement it, or return "", get backupv1alpha1.BackupPathNested.
type BackupPathStyleProvider interface {
	BackupPathStyle() backupv1alpha1.BackupPathStyle
}

// BackupPathStyleOf returns the BackupPathStyle of provider: the one it
// declares through BackupPathStyleProvider, or BackupPathNested.
func BackupPathStyleOf(provider any) backupv1alpha1.BackupPathStyle {
	if p, ok := provider.(BackupPathStyleProvider); ok {
		if style := p.BackupPathStyle(); style != "" {
			return style
		}
	}
	return backupv1alpha1.BackupPathNested
}

// =============================================================================
// BACKUP IMPORTER (Optional interface for backup discovery / import)
// =============================================================================

// BackupImporter is an optional interface that providers implement to import
// restorable backups already sitting in a BackupStorage and turn them into
// Backup CRs.
type BackupImporter interface {
	// ImportBackups lists and parses the BackupStorage and returns the
	// discovered Backups to create along with the resulting import state.
	// The return Backups must be named deterministically based on the
	// storage path so concurrent imports are de-duplicated.
	// A returned error is treated as transient (the runtime retries);
	// a Failed State in the result is treated as terminal.
	ImportBackups(ctx context.Context, imp *backupv1alpha1.BackupImport, storage *backupv1alpha1.BackupStorage) (BackupImportExecutionStatus, error)
}

// =============================================================================
// UPGRADE PREFLIGHT (Optional interface for provider-specific upgrade checks)
// =============================================================================

// UpgradeProvider is an optional interface for provider-specific upgrade
// preflight checks beyond the generic catalog-membership and upgrade-path
// checks (see RunUpgradePreflight). Typical use is the bounded-deferral
// check: blocking an upgrade that would push an Instance with a deferred
// convergence outside the bundled operator's compatibility window.
//
// CheckUpgrade runs inside the chart's Helm pre-upgrade hook, not during
// reconciliation: the HookContext carries the Kubernetes client and context
// but no Instance. Issues with severity UpgradeError abort the upgrade.
type UpgradeProvider interface {
	CheckUpgrade(h *HookContext, target *corev1alpha1.ProviderSpec, instances []corev1alpha1.Instance) []UpgradeIssue
}

// =============================================================================
// MONITORING (Optional interfaces for the monitoring contract)
// =============================================================================

// MonitoringSourcesProvider is an optional interface a provider implements to
// publish what an Instance exposes to monitoring (credentials, OpenMetrics
// endpoints, native-protocol connection endpoints and log streams), which
// ExtensionManaged MonitoringClasses consume.
//
// A provider whose component types declare connection: Supported publishes,
// while RequiredSources().Connections asks for it, one connection endpoint
// per serving component and an Instance-owned Secret with the read-only
// monitoring user under the CredentialProfileMonitor profile. It also renders
// Context.MonitoringPodAnnotations(component) into each component's pod
// template on every Sync, for classes whose agents discover databases
// through pod annotations.
//
// A provider whose component types declare logs publishes one log stream per
// container stream being written, whatever RequiredSources().Logs says: a
// logs.source: Native stream is the container's stdout, which is there
// anyway. The stream's types must be a subset of the types declared on that
// component. For logs.source: Sidecar the provider runs, while
// RequiredSources().Logs asks for it, a tailer container that streams the
// file-based logs to its stdout and publishes that container. Whether the
// engine writes a log at all (e.g. the slow log) stays with the engine
// configuration.
//
// When a provider implements MonitoringSourcesProvider or
// MonitoringIntegrationsProvider the runtime:
//   - watches the Instances' MonitoringBindings and the MonitoringDestinations
//     and MonitoringClasses they reference,
//   - writes Instance.status.monitoring and the MonitoringConfigured condition
//     after every successful Sync,
//   - writes the Configured condition of ProviderManaged bindings.
//
// The provider's RBAC must then grant, e.g. as these markers in its
// internal/provider/rbac.go (the namespaces get reads the kube-system UID that
// identifies the cluster):
//
//	// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses;monitoringdestinations;monitoringbindings,verbs=get;list;watch
//	// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringbindings/status,verbs=patch
//	// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get
type MonitoringSourcesProvider interface {
	// MonitoringSources returns the endpoints that are currently serving
	// and the log streams that are currently being written.
	// The runtime drops duplicate credential profiles and credentials whose
	// Secret is not controlled by the Instance; it drops endpoints and log
	// streams of component types the Provider does not declare or declares
	// with metrics None (connection None for connection endpoints, no logs
	// for log streams), endpoints and log streams whose pod selector lacks
	// the Instance label, metrics endpoints with a scheme other than http or
	// https, endpoints naming a credential profile missing from credentials,
	// and log streams without a container or with one longer than 63
	// characters, without types, with a repeated or undeclared type, with a
	// format other than JSON or Text, with a multilineStart on a JSON
	// stream, longer than 256 characters or that does not compile, and a
	// second stream of the same component and container; it keeps at most
	// 32 of each. Endpoints and log streams of a component type without a
	// kind, or whose kind differs from the type's declared kind
	// (Provider.spec.componentTypes.<type>.kind), are dropped too; an empty
	// kind is set to the declared one. The runtime overwrites identity.
	// Returning nil clears the published sources; an error keeps the
	// previous ones.
	MonitoringSources(c *Context) (*corev1alpha1.MonitoringSources, error)
}

// MonitoringIntegrationsProvider is an optional interface a provider
// implements to fulfil ProviderManaged MonitoringClasses through its engine
// operator's native integration (e.g. PMM).
//
// The provider renders the integration inside Sync, on the same Apply as the
// rest of the engine CR, from the binding of Context.MonitoringBindings()
// whose Apply is true. Whether the integration runs at all is gated on
// Context.RequiredSources(): req.Integrations["pmm"].Else(livePMMEnabled),
// so a live integration is held, not removed, while its requirement is
// Unresolved. The runtime writes the bindings' Configured condition from
// Sync success and from the results staged with
// Context.SetMonitoringBindingResult, and RenderFailed for a binding whose
// integration MonitoringIntegrations does not list. A binding that cannot be
// rendered must be staged, never returned as a Sync error.
//
// The runtime re-runs Sync for an Instance when a destination it is bound to
// changes, status included, and when that destination's credentials Secret
// is created, changed or deleted, so a rotated token or a Secret created
// after a RenderFailed is rendered without waiting for a resync.
type MonitoringIntegrationsProvider interface {
	// MonitoringIntegrations returns the integration names the provider
	// renders, matching Provider.spec.monitoring.integrations.
	MonitoringIntegrations() []string
}

// =============================================================================
// BASE PROVIDER
// =============================================================================

// BaseProvider provides default implementations for common Provider methods.
// Embed this in your provider struct to inherit defaults.
type BaseProvider struct {
	ProviderName string
	SchemeFuncs  []func(*runtime.Scheme) error
	WatchConfigs []WatchConfig

	shippedBackupClasses []backupv1alpha1.BackupClass
}

// ShippedBackupClassesProvider is implemented by every provider that embeds
// BaseProvider. When ShippedBackupClasses returns classes, the runtime claims
// every BackupClass whose spec.providerManaged.providerRef names the
// provider: it server-side-applies the class's Accepted
// condition, with the class generation it judged, under
// contract.ProviderStatusFieldOwner:
//   - True (Accepted) when the provider ships a class of that name with the
//     same capabilities: the whole spec except displayName, description and
//     uiSchema, compared after the CRD's defaults, so a class the API server
//     defaulted is not drifted;
//   - False (UnknownClass) when it ships none of that name;
//   - False (SpecDrift) when the capabilities differ, naming the fields;
//   - Unknown (NewerDefinition or OlderDefinition) when the class is stamped
//     with another provider release (backupv1alpha1.ProviderVersionAnnotation)
//     than the shipped class, as during an upgrade. An unstamped class is
//     compared by capabilities.
//
// Classes naming another provider are ignored. Core publishes the outcome
// in BackupClass.status.providers, which the runtime then reads: an Instance
// whose class is not Compatible there is held (BackupClassPending) or
// rejected (BackupClassIncompatible).
//
// The provider's RBAC must then grant, e.g. as these markers in its
// internal/provider/rbac.go (the runtime also reads the BackupStorageClass of
// each storage, to check that a storage's published verdict is current):
//
//	// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses;backupstorageclasses,verbs=get;list;watch
//	// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses/status,verbs=patch
type ShippedBackupClassesProvider interface {
	ShippedBackupClasses() []backupv1alpha1.BackupClass
}

// SetShippedBackupClasses records the BackupClasses the provider ships, the
// classes provider-sdk generates from definition/backupclasses and embeds in
// the binary. They are what the provider claims: a ProviderManaged class
// naming the provider is Accepted when it matches one of them (see
// ShippedBackupClassesProvider).
func (b *BaseProvider) SetShippedBackupClasses(classes []backupv1alpha1.BackupClass) {
	b.shippedBackupClasses = make([]backupv1alpha1.BackupClass, len(classes))
	for i := range classes {
		classes[i].DeepCopyInto(&b.shippedBackupClasses[i])
	}
}

// ShippedBackupClasses returns the classes recorded by
// SetShippedBackupClasses.
func (b *BaseProvider) ShippedBackupClasses() []backupv1alpha1.BackupClass {
	return b.shippedBackupClasses
}

func (b *BaseProvider) Name() string {
	return b.ProviderName
}

func (b *BaseProvider) Types() func(*runtime.Scheme) error {
	if len(b.SchemeFuncs) == 0 {
		return nil
	}
	return func(s *runtime.Scheme) error {
		for _, fn := range b.SchemeFuncs {
			if err := fn(s); err != nil {
				return err
			}
		}
		return nil
	}
}

// Watches returns the configured watch configurations.
func (b *BaseProvider) Watches() []WatchConfig {
	return b.WatchConfigs
}

// =============================================================================
// SCHEMA PROVIDER (Optional interface for HTTP server)
// =============================================================================

// TopologyComponentDefinition defines a component within a topology with its metadata.
type TopologyComponentDefinition struct {
	// Optional indicates if this component is optional in the topology.
	// If false, the component is required.
	Optional bool

	// Defaults provides default values for this component in this topology.
	Defaults map[string]interface{}
}
