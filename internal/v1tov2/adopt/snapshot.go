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

package adopt

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// snapshot records the database before its Instance exists, once.
func (a *adoption) snapshot(ctx context.Context, sc *steps.Context) error {
	s, err := takeSnapshot(ctx, sc.Client, a.db, time.Now())
	if err != nil {
		return err
	}
	if err := a.db.checkSnapshot(s); err != nil {
		return err
	}
	kept, err := state.SaveSnapshot(ctx, sc.Client, a.opts.SystemNamespace, s)
	if err != nil {
		return err
	}
	if kept != s {
		sc.Out.Actionf("keep the snapshot taken at %s", kept.At.UTC().Format(time.RFC3339))
		return nil
	}
	secrets := 0
	for _, keys := range kept.Credentials {
		secrets += len(keys)
	}
	sc.Out.Actionf("%s (uid %s), %d PVCs, %d pods, %d credential keys", kept.CR.Kind, kept.CR.UID, len(kept.PVCs), len(kept.Pods), secrets)
	return nil
}

// checkSnapshot returns an error when s found no PVC of the database, or
// no pod of one the plan counts pods of: verify would then compare empty
// sets and find nothing changed.
func (d *Database) checkSnapshot(s *state.Snapshot) error {
	sel := selector(d.Engine(), d.Plan.Name)
	if len(s.PVCs) == 0 {
		return fmt.Errorf("found no PVC of %s labelled %v, so the tool couldn't check its volumes are kept: "+
			"check the labels of its PVCs, and report it", d.Key(), sel,
		)
	}
	if len(s.Pods) == 0 && d.Plan.Restarts.Pods > 0 {
		return fmt.Errorf("found no pod of %s labelled %v, while the plan counts %d: "+
			"wait for its pods to run, then run adopt again", d.Key(), sel, d.Plan.Restarts.Pods,
		)
	}
	return nil
}

// takeSnapshot records the database d as it is.
func takeSnapshot(ctx context.Context, c client.Reader, d *Database, now time.Time) (*state.Snapshot, error) {
	cr, err := d.cr(ctx, c)
	if err != nil {
		return nil, err
	}
	s := &state.Snapshot{
		Namespace:   d.Plan.Namespace,
		Name:        d.Plan.Name,
		Engine:      d.Plan.Engine,
		At:          *state.Now(now),
		CR:          kube.RefOf(cr),
		PVCs:        make(map[string]types.UID),
		Credentials: make(map[string]map[string]string),
	}
	sel := selector(d.Engine(), d.Plan.Name)
	var pvcs corev1.PersistentVolumeClaimList
	if err := c.List(ctx, &pvcs, client.InNamespace(d.Plan.Namespace), sel); err != nil {
		return nil, fmt.Errorf("list the PVCs of %s: %w", d.Key(), err)
	}
	for _, p := range pvcs.Items {
		s.PVCs[p.Name] = p.UID
	}
	if s.Pods, err = pods(ctx, c, d); err != nil {
		return nil, err
	}
	names, err := d.credentialSecrets(ctx, c, cr)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		sec := &corev1.Secret{}
		err := c.Get(ctx, types.NamespacedName{Namespace: d.Plan.Namespace, Name: name}, sec)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read Secret %s/%s: %w", d.Plan.Namespace, name, err)
		}
		s.Credentials[name] = hashKeys(sec.Data)
	}
	return s, nil
}

// pods returns the pods of the database's StatefulSets and Deployments,
// leaving out those of Jobs, such as backups, and those going away.
func pods(ctx context.Context, c client.Reader, d *Database) ([]state.PodRecord, error) {
	var l corev1.PodList
	if err := c.List(ctx, &l, client.InNamespace(d.Plan.Namespace), selector(d.Engine(), d.Plan.Name)); err != nil {
		return nil, fmt.Errorf("list the pods of %s: %w", d.Key(), err)
	}
	var out []state.PodRecord
	for i := range l.Items {
		p := &l.Items[i]
		if p.DeletionTimestamp != nil || !ownedByWorkload(p) {
			continue
		}
		r := state.PodRecord{Namespace: p.Namespace, Name: p.Name, UID: p.UID, Restarts: make(map[string]int32)}
		for _, cs := range p.Status.ContainerStatuses {
			r.Restarts[cs.Name] = cs.RestartCount
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b state.PodRecord) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func ownedByWorkload(p *corev1.Pod) bool {
	for _, o := range p.OwnerReferences {
		if o.Kind == "StatefulSet" || o.Kind == "ReplicaSet" {
			return true
		}
	}
	return false
}
