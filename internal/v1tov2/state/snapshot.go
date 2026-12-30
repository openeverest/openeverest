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

package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

const (
	// snapshotPrefix prefixes the names of the Secrets that hold the adopt
	// snapshots.
	snapshotPrefix = "openeverest-v1-to-v2-adopt."
	// SnapshotLabel marks the Secrets that hold the adopt snapshots.
	SnapshotLabel = annotationPrefix + "adopt-snapshot"
	snapshotKey   = "snapshot.json"
)

// ErrNoSnapshot is the error of LoadSnapshot when adopt took no snapshot
// of the database.
var ErrNoSnapshot = errors.New("no adopt snapshot")

// Snapshot is a database as adopt found it before creating its Instance:
// what the adoption must keep, and the pods it may replace. adopt verifies
// the database against it, and finalize again before it removes v1.
type Snapshot struct {
	Namespace string      `json:"namespace"`
	Name      string      `json:"name"`
	Engine    string      `json:"engine"`
	At        metav1.Time `json:"at"`
	// CR is the Percona custom resource.
	CR kube.ObjRef `json:"cr"`
	// PVCs are the UIDs of the database's PersistentVolumeClaims, by name.
	PVCs map[string]types.UID `json:"pvcs,omitempty"`
	// Pods are the database's pods, with their restarts.
	Pods []PodRecord `json:"pods,omitempty"`
	// Credentials are the SHA-256 of each key of each Secret that holds a
	// credential or a key of the database, by Secret name and key: never
	// the values.
	Credentials map[string]map[string]string `json:"credentials,omitempty"`
}

// Key returns namespace/name.
func (s *Snapshot) Key() string { return s.Namespace + "/" + s.Name }

// snapshotName returns the name of the Secret of the snapshot of the
// database namespace/name. A namespace has no dot, so the name is unique.
func snapshotName(namespace, name string) string {
	return snapshotPrefix + namespace + "." + name
}

// SaveSnapshot writes s, in the system namespace, unless a snapshot of the
// database is there already: a snapshot is written once, so that an
// adoption run again compares with the database before its first run. It
// returns the snapshot kept: s itself when it wrote s.
func SaveSnapshot(ctx context.Context, c client.Client, systemNS string, s *Snapshot) (*Snapshot, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("encode the snapshot of %s: %w", s.Key(), err)
	}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: systemNS,
			Name:      snapshotName(s.Namespace, s.Name),
			Labels:    map[string]string{ManagedByLabel: ManagedBy, SnapshotLabel: "true"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{snapshotKey: data},
	}
	err = c.Create(ctx, sec)
	if apierrors.IsAlreadyExists(err) {
		return LoadSnapshot(ctx, c, systemNS, s.Namespace, s.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("write the snapshot of %s: %w", s.Key(), err)
	}
	return s, nil
}

// LoadSnapshot returns the snapshot of the database namespace/name. The
// error wraps ErrNoSnapshot when there is none.
func LoadSnapshot(ctx context.Context, c client.Reader, systemNS, namespace, name string) (*Snapshot, error) {
	sec := &corev1.Secret{}
	key := types.NamespacedName{Namespace: systemNS, Name: snapshotName(namespace, name)}
	if err := c.Get(ctx, key, sec); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w of %s/%s", ErrNoSnapshot, namespace, name)
		}
		return nil, fmt.Errorf("read the snapshot of %s/%s: %w", namespace, name, err)
	}
	if sec.Labels[ManagedByLabel] != ManagedBy {
		return nil, fmt.Errorf("the Secret %s/%s isn't the tool's", systemNS, sec.Name)
	}
	s := &Snapshot{}
	if err := json.Unmarshal(sec.Data[snapshotKey], s); err != nil {
		return nil, fmt.Errorf("decode the snapshot of %s/%s: %w", namespace, name, err)
	}
	return s, nil
}

// DeleteSnapshots deletes every adopt snapshot.
func DeleteSnapshots(ctx context.Context, c client.Client, systemNS string) error {
	var l corev1.SecretList
	if err := c.List(ctx, &l, client.InNamespace(systemNS), client.MatchingLabels{ManagedByLabel: ManagedBy, SnapshotLabel: "true"}); err != nil {
		return fmt.Errorf("list the adopt snapshots: %w", err)
	}
	for i := range l.Items {
		uid := l.Items[i].UID
		if err := c.Delete(ctx, &l.Items[i], client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete the adopt snapshot %s: %w", l.Items[i].Name, err)
		}
	}
	return nil
}
