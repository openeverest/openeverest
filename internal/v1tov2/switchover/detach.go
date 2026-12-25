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

package switchover

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

const (
	// inUseProtection keeps a v1 BackupStorage or MonitoringConfig while
	// something uses it. finalize removes it last: the credentials Secrets
	// of the storages must be handed over to v2 first.
	inUseProtection = "everest.percona.com/in-use-protection"
)

// perconaBackupKinds are the kinds of the Percona operators' backups,
// whose finalizer delete-backup deletes the backup's data in object
// storage when the backup resource goes.
func perconaBackupKinds() []schema.GroupVersionKind {
	return []schema.GroupVersionKind{
		{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBClusterBackup"},
		{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDBBackup"},
		{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGBackup"},
	}
}

// backupDataFinalizers are the finalizers of the Percona backups that
// delete their data.
func backupDataFinalizers() []string {
	return []string{"percona.com/delete-backup", "delete-backup"}
}

// v1Finalizer reports whether switch strips finalizer f from a v1 object
// of kind: v1's own finalizers, which nothing would ever remove once v1's
// operator is gone, but the in-use protection of storages and monitoring
// configurations, which finalize removes.
func v1Finalizer(kind, f string) bool {
	if f == inUseProtection && (kind == "BackupStorage" || kind == "MonitoringConfig") {
		return false
	}
	return strings.HasPrefix(f, ledger.V1Group+"/") || f == metav1.FinalizerDeleteDependents
}

// backupFinalizer reports whether f deletes a Percona backup's data.
func backupFinalizer(_, f string) bool {
	return slices.Contains(backupDataFinalizers(), f)
}

// finalizerChange is the finalizers detach removes from an object.
type finalizerChange struct {
	ref        kube.ObjRef
	finalizers []string
	strip      []string
}

// finalizerChanges returns the finalizers detach removes: v1's from the v1
// objects of the ledger, and those that delete backup data from the
// Percona backups of the DB namespaces.
func finalizerChanges(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]finalizerChange, error) {
	var out []finalizerChange
	add := func(u *unstructured.Unstructured, ref kube.ObjRef, strip func(kind, f string) bool) {
		ch := finalizerChange{ref: ref, finalizers: u.GetFinalizers()}
		for _, f := range ch.finalizers {
			if strip(ref.Kind, f) {
				ch.strip = append(ch.strip, f)
			}
		}
		if len(ch.strip) > 0 {
			out = append(out, ch)
		}
	}
	for _, ref := range l.V1Objects {
		u, err := getRecorded(ctx, sc.Client, ref)
		if err != nil {
			return nil, err
		}
		if u != nil {
			add(u, ref, v1Finalizer)
		}
	}
	for _, ns := range dbNamespaces(sc) {
		for _, gvk := range perconaBackupKinds() {
			items, err := kube.List(ctx, sc.Client, gvk, ns)
			if err != nil {
				return nil, err
			}
			for i := range items {
				add(&items[i], kube.ObjRef{
					APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind,
					Namespace: ns, Name: items[i].GetName(), UID: items[i].GetUID(),
				}, backupFinalizer,
				)
			}
		}
	}
	return out, nil
}

// detach removes the v1 finalizers from the v1 objects, and the
// finalizers that delete backup data from the Percona backups, so that
// deleting a v1 object or a backup resource later deletes neither a
// database nor its backups. It records what it removes before it does.
func (s *switcher) detach(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	changes, err := finalizerChanges(ctx, sc, l)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		sc.Out.Actionf("no finalizer to remove")
		return nil
	}
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		for _, ch := range changes {
			l.AddStrippedFinalizers(ch.ref, ch.strip...)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("record the finalizers to remove: %w", err)
	}
	for _, ch := range changes {
		if err := stripFinalizers(ctx, sc, ch); err != nil {
			return err
		}
	}
	return nil
}

// stripFinalizers removes ch's finalizers in a JSON patch that tests the
// object's UID and finalizers; on a failed test it reads them again and
// tries again, up to three times.
func stripFinalizers(ctx context.Context, sc *steps.Context, ch finalizerChange) error {
	for range 3 {
		kept := slices.DeleteFunc(slices.Clone(ch.finalizers), func(f string) bool { return slices.Contains(ch.strip, f) })
		o := op{Op: opReplace, Path: pathFinalizers, Value: kept}
		if len(kept) == 0 {
			o = op{Op: opRemove, Path: pathFinalizers}
		}
		ok, err := patchRecorded(ctx, sc.Client, ch.ref,
			[]testOp{{Op: opTest, Path: pathFinalizers, Value: ch.finalizers}}, []op{o},
		)
		if !errors.Is(err, errTestFailed) {
			if err == nil && ok {
				sc.Out.Actionf("remove the finalizers %s of %s", strings.Join(ch.strip, ", "), ch.ref)
			}
			return err
		}
		u, gerr := getRecorded(ctx, sc.Client, ch.ref)
		if gerr != nil || u == nil {
			return gerr
		}
		ch.finalizers = u.GetFinalizers()
		ch.strip = slices.DeleteFunc(slices.Clone(ch.finalizers), func(f string) bool { return !slices.Contains(ch.strip, f) })
		if len(ch.strip) == 0 {
			return nil
		}
	}
	return fmt.Errorf("remove the finalizers of %s: %w", ch.ref, errTestFailed)
}

// verifyDetach checks that no finalizer detach removes is left.
func (s *switcher) verifyDetach(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	changes, err := finalizerChanges(ctx, sc, l)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		left := make([]string, 0, len(changes))
		for _, ch := range changes {
			left = append(left, fmt.Sprintf("%s (%s)", ch.ref, strings.Join(ch.strip, ", ")))
		}
		return fmt.Errorf("finalizers are left: %s", strings.Join(left, "; "))
	}
	return nil
}
