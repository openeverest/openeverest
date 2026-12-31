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

import "strings"

// Legacy names: those of OpenEverest 1.x, which was Percona Everest, and
// those the pre-releases of OpenEverest 2 used before every identifier
// OpenEverest 2 creates said openeverest. Core and the provider runtime
// only ever read them, to recognise what an older install left behind, and
// never write them. Nothing but this file and the v1-to-v2 migration tool
// may use them.

const (
	// LegacyGroup is the API group of OpenEverest 1.x: an object or CRD of
	// this group belongs to a 1.x install.
	LegacyGroup = "everest.percona.com"

	// LegacyCRDLabel marked the core CRDs before CoreCRDLabel. The CRDs of
	// 1.x carry it too. On a CRD of an openeverest.io group it means a
	// stale install from before the rename: see IsStaleCoreCRD.
	LegacyCRDLabel = LegacyGroup + "/crd"

	// LegacyVersionLabel carried the release on the core CRDs of
	// 2.0.0-alpha.1, before CoreVersionKey.
	LegacyVersionLabel = LegacyGroup + "/version"
)

// Finalizers releases before the rename set. Whoever holds the finalizer
// that replaced one removes the legacy one whenever it sees it, so an
// object an older release wrote never hangs on deletion.
const (
	// LegacyProviderFinalizer is ProviderFinalizer before the rename.
	LegacyProviderFinalizer = LegacyGroup + "/provider-finalizer"
	// LegacyBackupFinalizer is the provider runtime's finalizer on
	// Backups before the rename.
	LegacyBackupFinalizer = LegacyGroup + "/backup-runtime-finalizer"
	// LegacyRestoreFinalizer is the provider runtime's finalizer on
	// Restores before the rename.
	LegacyRestoreFinalizer = LegacyGroup + "/restore-runtime-finalizer"
	// LegacyBackupStorageFinalizer is core's in-use protection finalizer
	// on BackupStorages before the rename.
	LegacyBackupStorageFinalizer = "backupstorage.backup.openeverest.io/in-use-protection"
	// LegacyMonitoringDestinationFinalizer is core's in-use protection
	// finalizer on MonitoringDestinations before the rename.
	LegacyMonitoringDestinationFinalizer = "monitoring.openeverest.io/in-use-protection"
)

// IsStaleCoreCRD reports whether a CRD, given by its name and labels, was
// installed by a release from before the rename: it belongs to an
// openeverest.io group and carries LegacyCRDLabel or LegacyVersionLabel.
// Such a CRD comes from a pre-release of OpenEverest 2, or from a group core
// no longer serves, and core refuses to install over it.
func IsStaleCoreCRD(name string, labels map[string]string) bool {
	if !strings.HasSuffix(name, ".openeverest.io") {
		return false
	}
	_, crd := labels[LegacyCRDLabel]
	_, version := labels[LegacyVersionLabel]
	return crd || version
}
