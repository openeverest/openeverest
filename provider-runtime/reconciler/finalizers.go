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

package reconciler

import (
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// runtimeFinalizer is a finalizer the runtime holds on the objects it
// cleans up after. A runtime from before the rename held it under its
// legacy name, which the runtime treats as the current one and removes
// whenever it sees it, so an object an older runtime wrote never hangs on
// deletion.
type runtimeFinalizer string

const (
	// instanceFinalizer is held on the Instances the runtime picks up,
	// until cleanup is done.
	instanceFinalizer runtimeFinalizer = contract.ProviderFinalizer
	// backupFinalizer is held on the Backups the runtime runs, until
	// CleanupBackup is done.
	backupFinalizer runtimeFinalizer = "backup.openeverest.io/backup-cleanup"
	// restoreFinalizer is held on the Restores the runtime runs, until
	// CleanupRestore is done.
	restoreFinalizer runtimeFinalizer = "backup.openeverest.io/restore-cleanup"
)

// name is the finalizer's name.
func (f runtimeFinalizer) name() string {
	return string(f)
}

// legacy is the finalizer's name before the rename.
func (f runtimeFinalizer) legacy() string {
	switch f {
	case instanceFinalizer:
		return contract.LegacyProviderFinalizer
	case backupFinalizer:
		return contract.LegacyBackupFinalizer
	case restoreFinalizer:
		return contract.LegacyRestoreFinalizer
	}
	return ""
}

// held reports whether obj carries the finalizer, under either name.
func (f runtimeFinalizer) held(obj client.Object) bool {
	return controllerutil.ContainsFinalizer(obj, f.name()) || controllerutil.ContainsFinalizer(obj, f.legacy())
}

// ensure adds the finalizer to obj in memory and removes the legacy name,
// and reports whether obj changed.
func (f runtimeFinalizer) ensure(obj client.Object) bool {
	removed := controllerutil.RemoveFinalizer(obj, f.legacy())
	added := controllerutil.AddFinalizer(obj, f.name())
	return removed || added
}

// release removes the finalizer from obj in memory, under either name.
func (f runtimeFinalizer) release(obj client.Object) {
	controllerutil.RemoveFinalizer(obj, f.legacy())
	controllerutil.RemoveFinalizer(obj, f.name())
}
