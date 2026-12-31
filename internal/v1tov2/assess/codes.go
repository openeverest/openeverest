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

package assess

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Code says what a finding is about. Codes don't change between releases of
// the tool, so scripts can rely on them; each always has the same severity.
type Code string

// Findings about the installation.
const (
	// NoRelease (blocker): there is no v1 Helm release by the name and in
	// the namespace given.
	NoRelease Code = "NoRelease"
	// ReleaseNotDeployed (blocker): the latest revision of the v1 Helm
	// release isn't deployed, e.g. an upgrade failed or is under way.
	ReleaseNotDeployed Code = "ReleaseNotDeployed"
	// V1VersionUnknown (blocker): the chart of the v1 Helm release has no
	// appVersion, or one that isn't a version.
	V1VersionUnknown Code = "V1VersionUnknown"
	// V1TooOld (blocker): v1 is older than providers.MinimumV1Version, which
	// the advice about provider releases never goes below either.
	V1TooOld Code = "V1TooOld"
	// DatabaseOutsideDBNamespaces (blocker): a namespace that isn't a DB
	// namespace has DatabaseClusters. v1's operator manages them if its
	// DB_NAMESPACES lists the namespace, but the tool upgrades only the
	// databases of the DB namespaces, and removing v1 would remove the
	// others.
	DatabaseOutsideDBNamespaces Code = "DatabaseOutsideDBNamespaces"
	// NoDatabases (warning): v1 manages no databases.
	NoDatabases Code = "NoDatabases"
	// UnusedAzureBackupStorage (warning): a BackupStorage that no database
	// writes to or keeps backups in is Azure Blob Storage, which v2 doesn't
	// support. It isn't carried over.
	UnusedAzureBackupStorage Code = "UnusedAzureBackupStorage"
	// UnusedPMM2Monitoring (warning): a MonitoringConfig that no database
	// uses is of a PMM 2 server, which v2 doesn't support. It isn't carried
	// over.
	UnusedPMM2Monitoring Code = "UnusedPMM2Monitoring"
	// GitOpsManaged (warning): a GitOps controller, Argo CD, Flux or
	// Rancher Fleet, applies v1 objects the migration removes or changes:
	// v1's Helm releases, its namespace and DB namespaces, DatabaseClusters,
	// BackupStorages or MonitoringConfigs, as their labels and annotations
	// show. It would fight the migration, so it must be
	// paused first. One finding per controller.
	GitOpsManaged Code = "GitOpsManaged"
	// APIGroupDiscoveryFailed (warning): discovery of an API group version
	// fails. switch works around what is broken before it starts, but the
	// cluster has the problem already.
	APIGroupDiscoveryFailed Code = "APIGroupDiscoveryFailed"
	// APIServiceUnavailable (warning): an APIService isn't Available, as
	// for APIGroupDiscoveryFailed.
	APIServiceUnavailable Code = "APIServiceUnavailable"
	// WebhookServiceUnavailable (warning): the Service an admission webhook
	// calls doesn't exist or has no ready endpoints, as for
	// APIGroupDiscoveryFailed.
	WebhookServiceUnavailable Code = "WebhookServiceUnavailable"
	// APIHealthUnchecked (warning): the check of what of the cluster's API
	// is broken already, as for APIGroupDiscoveryFailed, couldn't be made,
	// e.g. for a permission missing, so it reports nothing.
	APIHealthUnchecked Code = "APIHealthUnchecked"
	// UnusedProviderPin (warning): --provider pins the release of an engine
	// no database uses, or of monitoring-pmm while no database is
	// monitored. The pin is ignored.
	UnusedProviderPin Code = "UnusedProviderPin"
)

// Findings about an engine, which concern each of its databases.
const (
	// OperatorVersionsDiffer (blocker): the DB namespaces run different
	// minor versions of the engine's operator, while v2 runs one operator
	// per engine for the whole cluster.
	OperatorVersionsDiffer Code = "OperatorVersionsDiffer"
	// OperatorUpgradeInProgress (blocker): OLM is upgrading the engine's
	// operator in a DB namespace: it has more than one ClusterServiceVersion
	// of it.
	OperatorUpgradeInProgress Code = "OperatorUpgradeInProgress"
	// OperatorNotReady (blocker): the ClusterServiceVersion of the engine's
	// operator in a DB namespace isn't Succeeded.
	OperatorNotReady Code = "OperatorNotReady"
	// OperatorNotFound (warning): a DB namespace with databases of the
	// engine has no ClusterServiceVersion of its operator.
	OperatorNotFound Code = "OperatorNotFound"
	// NoProviderRelease (blocker): no release of the engine's provider can
	// take its databases over: none meets every rule of provider selection.
	// The message says how each release considered breaks them; the remedy
	// says what to do.
	NoProviderRelease Code = "NoProviderRelease"
	// ProviderPinBelowFloor (warning): the release --provider pins is below
	// the oldest release adoption is known to work with, or the Plugin Hub
	// index gives it an adoption status this version of the tool doesn't
	// know. A finding about the installation when the pin is of
	// monitoring-pmm.
	ProviderPinBelowFloor Code = "ProviderPinBelowFloor"
)

// Findings about a database. A backup, restore or data import in progress
// whose database doesn't exist is a finding about the installation.
const (
	// UnknownEngine (blocker): the database's engine isn't one of v1's.
	UnknownEngine Code = "UnknownEngine"
	// PerconaClusterMissing (blocker): the Percona custom resource v1
	// renders the database into doesn't exist.
	PerconaClusterMissing Code = "PerconaClusterMissing"
	// Paused (blocker): the database is paused.
	Paused Code = "Paused"
	// NotReady (blocker): the database, or its Percona custom resource,
	// isn't ready.
	NotReady Code = "NotReady"
	// SplitHorizonDNS (blocker): the database uses split-horizon DNS, which
	// v2 doesn't support.
	SplitHorizonDNS Code = "SplitHorizonDNS"
	// AzureBackupStorage (blocker): a backup schedule of the database,
	// enabled or not, or its point-in-time recovery, if enabled, writes to
	// Azure Blob Storage, which v2 doesn't support.
	AzureBackupStorage Code = "AzureBackupStorage"
	// GCSStorage (blocker): a backup schedule of a MongoDB or PostgreSQL
	// database, enabled or not, or its point-in-time recovery, if enabled,
	// writes to Google Cloud Storage, which v2's backups of those engines
	// don't support yet.
	GCSStorage Code = "GCSStorage"
	// AzureBackups (warning): backups of the database are kept in Azure
	// Blob Storage. v2 won't list them or restore from them; the upgrade
	// leaves their data in place.
	AzureBackups Code = "AzureBackups"
	// GCSBackups (warning): backups of a MongoDB or PostgreSQL database are
	// kept in Google Cloud Storage. v2 lists them, but can't restore those
	// engines from Google Cloud Storage yet; the upgrade leaves their data
	// in place.
	GCSBackups Code = "GCSBackups"
	// PMM2Monitoring (blocker, ignorable): the database is monitored by a PMM 2
	// server, which v2 doesn't support: the PMM server answers so when
	// assess asks it (GET /v1/version), or else the MonitoringConfig's
	// status.pmmServerVersion says so; or v1 set the database's PMM client
	// up for PMM 2, with a PMM 2 client image or a PMM 2 API key and no PMM
	// 3 token. Ignored, the database is upgraded without monitoring.
	PMM2Monitoring Code = "PMM2Monitoring"
	// PMMVersionUnknown (warning): the database is monitored by a PMM
	// server whose version assess couldn't learn: the server didn't answer
	// assess and v1 didn't record it, or, when assess didn't ask, its PMM
	// client has neither a PMM 3 token nor anything of PMM 2.
	PMMVersionUnknown Code = "PMMVersionUnknown"
	// BackupInProgress (blocker): v1 is taking or deleting a backup.
	BackupInProgress Code = "BackupInProgress"
	// RestoreInProgress (blocker): v1 is restoring a backup.
	RestoreInProgress Code = "RestoreInProgress"
	// DataImportInProgress (blocker): v1 is importing data.
	DataImportInProgress Code = "DataImportInProgress"
	// CRVersionOutsideWindow (blocker): the crVersion of the database's
	// Percona custom resource is outside the window of the operator the
	// provider release bundles, so that release can't take it over. Without
	// a release chosen, the release is the one the engine's
	// NoProviderRelease works from.
	CRVersionOutsideWindow Code = "CRVersionOutsideWindow"
	// EngineBuildNotBundled (blocker): the provider release has no bundle
	// for the engine build the database runs, as for CRVersionOutsideWindow.
	EngineBuildNotBundled Code = "EngineBuildNotBundled"
	// ResourcesBelowProviderMinimum (blocker): the engine's CPU or memory
	// limit, or its storage, is below what the provider release admits:
	// the chosen one, or else the one NoProviderRelease works from, or else
	// the newest.
	ResourcesBelowProviderMinimum Code = "ResourcesBelowProviderMinimum"
	// NotAdmittedByProvider (blocker): the provider release refuses the
	// database as it is, for its name, its number of members, its number
	// of config servers, or a buffer pool that doesn't fit its memory (as
	// for BufferPoolExceedsMemory), as for ResourcesBelowProviderMinimum.
	NotAdmittedByProvider Code = "NotAdmittedByProvider"
	// BufferPoolExceedsMemory (warning): the innodb_buffer_pool_size of a
	// PXC database's MySQL configuration is larger than its memory limit,
	// as with the configuration v1 gives every PXC cluster below 8G on one
	// below 1.4G. It runs, but a restore of it in v2 would be OOMKilled
	// (provider-percona-xtradb-cluster#97). A NotAdmittedByProvider blocker
	// instead, when the provider release refuses it at admission
	// (providers.DefaultBufferPoolRules).
	BufferPoolExceedsMemory Code = "BufferPoolExceedsMemory"
	// NoMonitoringRelease (blocker): the database is monitored, and no
	// release of monitoring-pmm can take its monitoring over.
	NoMonitoringRelease Code = "NoMonitoringRelease"
	// NoRecentBackup (blocker, raised by prepare): the database has no
	// successful backup newer than --max-backup-age, and prepare doesn't
	// take one: without --take-backups, or with no storage to take it to.
	// Ignored, the database is migrated without a recent backup.
	NoRecentBackup Code = "NoRecentBackup"
)

// Ignorable reports whether --ignore-blocker may ignore the blocker code:
// whether the upgrade can proceed despite it, with a known, reported
// outcome. Codes are not ignorable unless listed here, so that a new
// blocker never is by mistake. Those that guard the data or the hand-over
// of the databases, such as NotReady, PerconaClusterMissing,
// OperatorNotReady or SplitHorizonDNS, never are. Ignored,
// NoMonitoringRelease migrates the monitored databases without their
// monitoring, and plan notes it on each.
func Ignorable(c Code) bool {
	switch c { //nolint:exhaustive // the codes not listed aren't ignorable.
	case PMM2Monitoring, NoMonitoringRelease, NoRecentBackup:
		return true
	default:
		return false
	}
}

// IgnorableCodes returns the codes Ignorable allows, sorted.
func IgnorableCodes() []Code {
	return []Code{NoMonitoringRelease, NoRecentBackup, PMM2Monitoring}
}

// ErrNotIgnorable is the error of ParseIgnored for a code that may not be
// ignored.
var ErrNotIgnorable = errors.New("not a blocker that may be ignored")

// ParseIgnored returns the codes of --ignore-blocker, or an error that
// wraps ErrNotIgnorable for one that isn't Ignorable.
func ParseIgnored(codes []string) ([]Code, error) {
	out := make([]Code, 0, len(codes))
	for _, s := range codes {
		c := Code(strings.TrimSpace(s))
		if !Ignorable(c) {
			names := make([]string, 0, len(IgnorableCodes()))
			for _, ic := range IgnorableCodes() {
				names = append(names, string(ic))
			}
			return nil, fmt.Errorf("--ignore-blocker=%s: %w; those that may: %s", s, ErrNotIgnorable, strings.Join(names, ", "))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}
