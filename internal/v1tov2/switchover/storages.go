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
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// acceptTimeout bounds the wait for the v2 controller to accept the
// storages and destinations created.
const acceptTimeout = time.Minute

// createStorages creates the v2 BackupStorages and MonitoringDestinations
// of the plan, and the monitoring token Secrets they reference. The
// BackupStorages' credentials Secrets got v2's labels at owner-audit,
// while v1's operator, which would have taken them back, was stopped.
// Each object created is marked with the migration's ID: one that exists
// without it, or with other content, fails the step rather than being
// taken over.
func (s *switcher) createStorages(ctx context.Context, sc *steps.Context) error {
	if sc.Plan == nil {
		return nil
	}
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return err
	}
	for _, t := range sc.Plan.Secrets.TokenCopies {
		if err := copyToken(ctx, sc, t, p.MigrationID); err != nil {
			return err
		}
	}
	var created []*unstructured.Unstructured
	for _, obj := range slices.Concat(sc.Plan.MonitoringDestinations, sc.Plan.BackupStorages) {
		u, err := createOurs(ctx, sc, obj, p.MigrationID)
		if err != nil {
			return err
		}
		created = append(created, u)
	}
	if len(created) == 0 {
		return nil
	}
	return s.wait(ctx, sc, "v2 to accept them", acceptTimeout, func(ctx context.Context) (bool, string, error) {
		var pending, rejected []string
		for _, u := range created {
			live := u.DeepCopy()
			if err := sc.Client.Get(ctx, client.ObjectKeyFromObject(u), live); err != nil {
				return false, "", err
			}
			conds, _, _ := unstructured.NestedSlice(live.Object, "status", "conditions")
			if len(conds) == 0 {
				pending = append(pending, live.GetKind()+" "+live.GetName())
				continue
			}
			rejected = append(rejected, rejections(live, conds)...)
		}
		if len(rejected) > 0 {
			return false, "", steps.StopWaiting(fmt.Errorf("v2 rejects %s", strings.Join(rejected, "; ")))
		}
		return len(pending) == 0, "no status yet: " + strings.Join(pending, ", "), nil
	})
}

// rejections returns why v2 rejects u, from its conditions conds: those
// that are false, but Deleting.
func rejections(u *unstructured.Unstructured, conds []any) []string {
	var out []string
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["status"] == string(metav1.ConditionFalse) && m["type"] != "Deleting" {
			out = append(out, fmt.Sprintf("%s %s/%s: %v: %v", u.GetKind(), u.GetNamespace(), u.GetName(), m["reason"], m["message"]))
		}
	}
	return out
}

// createOurs creates obj, marked with the migration's ID. An object of its
// name that exists counts as created only with that mark and obj's spec.
func createOurs(ctx context.Context, sc *steps.Context, obj *unstructured.Unstructured, migrationID string) (*unstructured.Unstructured, error) {
	u := obj.DeepCopy()
	mark(u, migrationID)
	err := sc.Client.Create(ctx, u)
	if err == nil {
		sc.Out.Actionf("create %s %s/%s", u.GetKind(), u.GetNamespace(), u.GetName())
		return u, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("create %s %s/%s: %w", u.GetKind(), u.GetNamespace(), u.GetName(), err)
	}
	live := obj.DeepCopy()
	if err := sc.Client.Get(ctx, client.ObjectKeyFromObject(obj), live); err != nil {
		return nil, err
	}
	if live.GetAnnotations()[state.CreatedByAnnotation] != migrationID {
		return nil, fmt.Errorf("%s %s/%s exists, and this migration didn't create it: move it away, or delete it, and run switch again",
			u.GetKind(), u.GetNamespace(), u.GetName(),
		)
	}
	if !equality.Semantic.DeepEqual(live.Object["spec"], obj.Object["spec"]) {
		return nil, fmt.Errorf("%s %s/%s, which this migration created, was changed since", u.GetKind(), u.GetNamespace(), u.GetName())
	}
	return live, nil
}

// mark marks u with the migration's ID.
func mark(u *unstructured.Unstructured, migrationID string) {
	a := u.GetAnnotations()
	if a == nil {
		a = make(map[string]string)
	}
	a[state.CreatedByAnnotation] = migrationID
	u.SetAnnotations(a)
}

// copyToken copies a v1 monitoring configuration's API key into the token
// Secret its MonitoringDestination references.
func copyToken(ctx context.Context, sc *steps.Context, t planfile.TokenCopy, migrationID string) error {
	src := &corev1.Secret{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Source}, src); err != nil {
		return fmt.Errorf("read the Secret %s/%s: %w", t.Namespace, t.Source, err)
	}
	value, ok := src.Data[t.SourceKey]
	if !ok {
		return fmt.Errorf("the Secret %s/%s has no key %s", t.Namespace, t.Source, t.SourceKey)
	}
	dst := &corev1.Secret{Type: corev1.SecretTypeOpaque, Data: map[string][]byte{t.TargetKey: value}}
	dst.Name, dst.Namespace = t.Target, t.Namespace
	dst.Annotations = map[string]string{state.CreatedByAnnotation: migrationID}
	err := sc.Client.Create(ctx, dst)
	if err == nil {
		sc.Out.Actionf("copy the key %s of the Secret %s/%s to %s", t.SourceKey, t.Namespace, t.Source, t.Target)
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create the Secret %s/%s: %w", t.Namespace, t.Target, err)
	}
	live := &corev1.Secret{}
	if err := sc.Client.Get(ctx, client.ObjectKeyFromObject(dst), live); err != nil {
		return err
	}
	if live.Annotations[state.CreatedByAnnotation] != migrationID || !bytes.Equal(live.Data[t.TargetKey], value) {
		return fmt.Errorf("the Secret %s/%s exists with other content, and this migration didn't create it", t.Namespace, t.Target)
	}
	return nil
}
