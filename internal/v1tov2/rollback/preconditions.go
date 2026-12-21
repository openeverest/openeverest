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
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// userKinds are the v2 kinds a user may have created through v2 since
// switch. The migration creates no Instance, Backup or Restore before
// adopt, and marks the BackupStorages and MonitoringDestinations it
// creates as its own.
func userKinds() []schema.GroupVersionKind {
	v2 := v2Kinds()
	kinds := make([]schema.GroupVersionKind, 0, 3+len(v2))
	kinds = append(kinds,
		corev1alpha1.GroupVersion.WithKind("Instance"),
		backupv1alpha1.GroupVersion.WithKind("Backup"),
		backupv1alpha1.GroupVersion.WithKind("Restore"),
	)
	return append(kinds, v2...)
}

// CheckNoUserV2Objects returns an error that wraps report.ErrPrecondition
// when v2 holds objects the migration didn't create: a database, backup
// or restore made through v2 since switch, or a storage or destination
// that isn't the migration's. Rollback uninstalls v2, so it would orphan
// them, or wait for v2 to release them after it had already started; it
// refuses before it changes anything instead.
func CheckNoUserV2Objects(ctx context.Context, c client.Reader) error {
	var found []string
	for _, gvk := range userKinds() {
		items, err := kube.List(ctx, c, gvk, "")
		if err != nil {
			return err
		}
		for i := range items {
			if !isOurs(&items[i]) {
				found = append(found, fmt.Sprintf("%s %s/%s", gvk.Kind, items[i].GetNamespace(), items[i].GetName()))
			}
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("%w: rollback to v1 is not available while v2 holds objects the migration didn't create, which uninstalling v2 would orphan: %s. "+
			"Delete them through v2 (or adopt the databases instead of rolling back), then run rollback again",
			report.ErrPrecondition, strings.Join(found, ", "),
		)
	}
	return nil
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
