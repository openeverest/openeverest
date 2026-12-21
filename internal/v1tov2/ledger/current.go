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

package ledger

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// ErrChanged is the error of CheckCurrent when the v1 installation changed
// since prepare recorded the ledger.
var ErrChanged = errors.New("the v1 installation changed since prepare")

// CheckCurrent checks that the v1 installation is still the one l
// records: the system namespace, the revision of each v1 Helm release and
// its record, no new v1 release, the DB namespaces, and the Percona custom
// resources. Its error wraps ErrChanged and lists, sorted, what changed;
// plan and prepare must then run again. switchover calls it before it
// changes anything: it acts on the objects of the ledger only, and rollback
// reinstalls v1 from the revisions it records. It reads release records
// and lists namespaces and Percona custom resources, nothing else.
func CheckCurrent(ctx context.Context, c client.Reader, l *state.Ledger) error {
	if l == nil || len(l.V1Releases) == 0 {
		return fmt.Errorf("%w: the ledger records no v1 release", ErrChanged)
	}
	var changes []string
	system := l.V1Releases[0].Namespace
	var ns corev1.Namespace
	err := c.Get(ctx, client.ObjectKey{Name: system}, &ns)
	switch {
	case apierrors.IsNotFound(err):
		changes = append(changes, "namespace "+system+" is gone")
	case err != nil:
		return fmt.Errorf("get namespace %s: %w", system, err)
	case ns.UID != l.SystemNamespaceUID:
		changes = append(changes, "namespace "+system+" was recreated")
	}
	dbNamespaces, nsChanges, err := currentDBNamespaces(ctx, c, l)
	if err != nil {
		return err
	}
	changes = append(changes, nsChanges...)
	releaseChanges, err := releasesChanged(ctx, c, l, dbNamespaces)
	if err != nil {
		return err
	}
	changes = append(changes, releaseChanges...)
	crChanges, err := perconaCRsChanged(ctx, c, l, dbNamespaces)
	if err != nil {
		return err
	}
	changes = append(changes, crChanges...)
	if len(changes) == 0 {
		return nil
	}
	slices.Sort(changes)
	return fmt.Errorf("%w: %s; run plan and prepare again", ErrChanged, strings.Join(changes, "; "))
}

// currentDBNamespaces returns the names of v1's DB namespaces now, and how
// they differ from those l records.
func currentDBNamespaces(ctx context.Context, c client.Reader, l *state.Ledger) ([]string, []string, error) {
	var list corev1.NamespaceList
	if err := c.List(ctx, &list, client.MatchingLabels{inventory.DBNamespaceLabel: inventory.DBNamespaceLabelValue}); err != nil {
		return nil, nil, fmt.Errorf("list the DB namespaces: %w", err)
	}
	recorded := make(map[string]types.UID, len(l.DBNamespaces))
	for _, n := range l.DBNamespaces {
		recorded[n.Name] = n.UID
	}
	var names, changes []string
	for i := range list.Items {
		n := &list.Items[i]
		names = append(names, n.Name)
		uid, ok := recorded[n.Name]
		switch {
		case !ok:
			changes = append(changes, "DB namespace "+n.Name+" was added")
		case uid != "" && uid != n.UID:
			changes = append(changes, "DB namespace "+n.Name+" was recreated")
		}
	}
	for _, n := range l.DBNamespaces {
		if !slices.Contains(names, n.Name) {
			changes = append(changes, "DB namespace "+n.Name+" is gone")
		}
	}
	slices.Sort(names)
	return names, changes, nil
}

// releasesChanged returns how the v1 releases differ from those l
// records: a release at another revision, or whose record was replaced,
// gone, or a new release of a DB namespace.
func releasesChanged(ctx context.Context, c client.Reader, l *state.Ledger, dbNamespaces []string) ([]string, error) {
	var changes []string
	known := make(map[string]bool, len(l.V1Releases))
	for _, r := range l.V1Releases {
		key := r.Namespace + "/" + r.Name
		known[key] = true
		records, err := helmx.Records(ctx, c, r.Namespace, r.Name)
		if err != nil {
			return nil, err
		}
		latest := helmx.Latest(records)
		if len(latest) == 0 {
			changes = append(changes, fmt.Sprintf("release %s (revision %d) is gone", key, r.Revision))
			continue
		}
		now := latest[0]
		if now.Revision != r.Revision {
			changes = append(changes, fmt.Sprintf("release %s is at revision %d, prepare recorded revision %d", key, now.Revision, r.Revision))
			continue
		}
		i := slices.IndexFunc(r.Records, func(ref kube.ObjRef) bool { return ref.Name == now.Secret.Name })
		if i >= 0 && r.Records[i].UID != "" && r.Records[i].UID != now.Secret.UID {
			changes = append(changes, fmt.Sprintf("release %s revision %d was replaced", key, r.Revision))
		}
	}
	for _, ns := range dbNamespaces {
		records, err := helmx.Records(ctx, c, ns, "")
		if err != nil {
			return nil, err
		}
		for _, r := range helmx.Latest(records) {
			if key := r.Namespace + "/" + r.Name; r.Chart == helmx.DBNamespaceChart && !known[key] {
				changes = append(changes, fmt.Sprintf("release %s (revision %d) was added", key, r.Revision))
			}
		}
	}
	return changes, nil
}

// perconaCRsChanged returns the Percona custom resources of the DB
// namespaces added or gone since l recorded them, by UID.
func perconaCRsChanged(ctx context.Context, c client.Reader, l *state.Ledger, dbNamespaces []string) ([]string, error) {
	recorded := make(map[types.UID]kube.ObjRef, len(l.PerconaCRs))
	for _, cr := range l.PerconaCRs {
		recorded[cr.UID] = cr.ObjRef
	}
	var changes []string
	seen := make(map[types.UID]bool)
	for _, e := range inventory.Engines() {
		gvk, _ := e.PerconaGVK()
		for _, ns := range dbNamespaces {
			list, err := kube.List(ctx, c, gvk, ns)
			if err != nil {
				return nil, err
			}
			for i := range list {
				seen[list[i].GetUID()] = true
				if _, ok := recorded[list[i].GetUID()]; !ok {
					changes = append(changes, fmt.Sprintf("%s %s/%s was added", gvk.Kind, ns, list[i].GetName()))
				}
			}
		}
	}
	for _, cr := range l.PerconaCRs {
		if !seen[cr.UID] {
			changes = append(changes, fmt.Sprintf("%s %s is gone", cr.Kind, cr.Key()))
		}
	}
	return changes, nil
}
