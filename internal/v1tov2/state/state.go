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

// Package state keeps what openeverest-v1-to-v2 must remember between its
// phases, in the cluster rather than only on the machine it runs on: the
// progress record, the lock against concurrent runs, the ledger of the v1
// objects it acts on, and blobs such as the export of v1.
//
// A lost work directory must not rule out a rollback, and two people must
// not run the tool against one cluster at once, hence the cluster.
package state

import "github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"

// Labels and annotations the tool puts on what it creates. Shared knowledge
// of the phases lives here, since phase packages never import each other.
const (
	// ManagedByLabel, with the value ManagedBy, marks the objects the tool
	// keeps its state in, and the objects it creates.
	ManagedByLabel = "app.kubernetes.io/managed-by"
	// ManagedBy is the value of ManagedByLabel.
	ManagedBy = "openeverest-v1-to-v2"

	// annotationPrefix prefixes the tool's labels and annotations.
	annotationPrefix = "openeverest-v1-to-v2.openeverest.io/"
	// CreatedByAnnotation marks, with the migration ID, an object the tool
	// created where ManagedByLabel would change its meaning.
	CreatedByAnnotation = annotationPrefix + "created-by"
	// InstalledByAnnotation marks, with the release name, every object a
	// fresh install of the tool's created, so that the recovery of an
	// interrupted install deletes only those.
	InstalledByAnnotation = annotationPrefix + "installed-by-release"
	// InitImagePinAnnotation marks a Percona custom resource whose init
	// image switch pinned, with the pin as JSON.
	InitImagePinAnnotation = annotationPrefix + "init-image-pin"
	// V1BackupLabel marks a Backup adopt converted from a v1
	// DatabaseClusterBackup, with the DatabaseClusterBackup's name, and
	// V1BackupUIDAnnotation with its UID.
	V1BackupLabel         = annotationPrefix + "v1-backup"
	V1BackupUIDAnnotation = annotationPrefix + "v1-backup-uid"
	// AdoptedFromUIDAnnotation marks an Instance with the UID of the
	// DatabaseCluster it adopts. It is the converter's key, which plan
	// writes: one key, in one place.
	AdoptedFromUIDAnnotation = instance.AnnotationAdoptedFromUID
)
