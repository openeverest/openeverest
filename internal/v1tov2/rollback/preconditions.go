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

package rollback

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	pkgcommon "github.com/openeverest/openeverest/v2/pkg/common"
)

// CheckNoUserV2Objects returns an error that wraps report.ErrPrecondition
// when v2 holds objects the migration didn't create, of any kind of v2's
// API groups: a database, backup or restore made through v2 since
// switch, a provider, preset, plugin or class installed since, or a
// storage or destination that isn't the migration's. Rollback uninstalls
// v2 and deletes its CRDs, so it would orphan or delete them, or stop
// half-way when a CRD still holds them; it refuses before it changes
// anything instead. An object is the migration's when the migration
// marked it so, a Helm release of l's v2 releases manages it, or it is
// owned by an object that is the migration's, as a MonitoringBinding is
// by its Instance, or it is a Backup an import of the migration's made.
func CheckNoUserV2Objects(ctx context.Context, c client.Reader, l *state.Ledger) error {
	crds, err := v2CRDs(ctx, c, time.Time{})
	if err != nil {
		return err
	}
	var objects []unstructured.Unstructured
	for i := range crds {
		items, err := crdObjectList(ctx, c, &crds[i])
		if err != nil {
			return err
		}
		objects = append(objects, items...)
	}
	imports := make(map[string]types.UID)
	for i := range objects {
		if u := &objects[i]; u.GroupVersionKind().GroupKind() == backupv1alpha1.GroupVersion.WithKind(kindBackupImport).GroupKind() {
			imports[u.GetNamespace()+"/"+u.GetName()] = u.GetUID()
		}
	}
	importedByOurs := func(u *unstructured.Unstructured, ours map[types.UID]bool) bool {
		name := u.GetLabels()[pkgcommon.BackupImportNameLabel]
		return name != "" && u.GroupVersionKind().GroupKind() == backupv1alpha1.GroupVersion.WithKind(kindBackup).GroupKind() && ours[imports[u.GetNamespace()+"/"+name]]
	}
	ours := make(map[types.UID]bool, len(objects))
	for changed := true; changed; {
		changed = false
		for i := range objects {
			u := &objects[i]
			if !ours[u.GetUID()] && (isOurs(u) || ofV2Release(u, l) || ownedBy(u, ours) || importedByOurs(u, ours)) {
				ours[u.GetUID()] = true
				changed = true
			}
		}
	}
	var found []string
	for i := range objects {
		u := &objects[i]
		if ours[u.GetUID()] {
			continue
		}
		name := u.GetName()
		if u.GetNamespace() != "" {
			name = u.GetNamespace() + "/" + name
		}
		found = append(found, fmt.Sprintf("%s %s (%s)", u.GetKind(), name, u.GroupVersionKind().Group))
	}
	if len(found) > 0 {
		slices.Sort(found)
		return fmt.Errorf("%w: rollback to v1 is not available while v2 holds objects the migration didn't create, which uninstalling v2 would orphan or delete: %s. "+
			"Delete them through v2 (or adopt the databases instead of rolling back), then run rollback again",
			report.ErrPrecondition, strings.Join(found, ", "),
		)
	}
	return nil
}

// ofV2Release reports whether a Helm release of l's v2 releases manages
// u.
func ofV2Release(u metav1.Object, l *state.Ledger) bool {
	if l == nil {
		return false
	}
	name, namespace := u.GetAnnotations()[helmReleaseNameAnnotation], u.GetAnnotations()[helmReleaseNamespaceAnnotation]
	return name != "" && slices.ContainsFunc(l.V2Releases, func(rr state.ReleaseRecord) bool {
		return rr.Name == name && rr.Namespace == namespace
	})
}

// ownedBy reports whether an owner of u is among owners, by UID.
func ownedBy(u metav1.Object, owners map[types.UID]bool) bool {
	return slices.ContainsFunc(u.GetOwnerReferences(), func(ref metav1.OwnerReference) bool { return owners[ref.UID] })
}

// SwitchStarted returns when switch first started, from what it records
// once: the snapshot of its first step. A re-run of switch moves the start
// of its phase, so that can't tell what switch created; it is used only
// when switch stopped before its snapshot, and so created nothing yet.
func SwitchStarted(p *state.Progress, l *state.Ledger) time.Time {
	if l != nil && l.SwitchSnapshot != nil && !l.SwitchSnapshot.At.IsZero() {
		return l.SwitchSnapshot.At.Time
	}
	if ph := p.Phases[state.PhaseSwitch]; ph != nil && ph.StartedAt != nil {
		return ph.StartedAt.Time
	}
	return time.Time{}
}
