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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

func TestLedgerMerges(t *testing.T) {
	t.Parallel()

	obj := kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "db", Name: "s", UID: "s1"}
	owner := metav1.OwnerReference{Kind: "DatabaseCluster", Name: "a", UID: "dc1"}
	l := &Ledger{}
	l.AddStrippedOwnerRefs(obj, owner)
	l.AddStrippedOwnerRefs(obj, owner, metav1.OwnerReference{Kind: "BackupStorage", Name: "b", UID: "bs1"})
	require.Len(t, l.StrippedOwnerRefs, 1)
	assert.Len(t, l.StrippedOwnerRefs[0].OwnerRefs, 2)

	l.AddStrippedFinalizers(obj, "a", "b")
	l.AddStrippedFinalizers(obj, "b", "c")
	require.Len(t, l.StrippedFinalizers, 1)
	assert.Equal(t, []string{"a", "b", "c"}, l.StrippedFinalizers[0].Finalizers)

	l.AddLabels(obj, map[string]string{"x": "1"})
	l.AddLabels(obj, map[string]string{"y": "2"})
	require.Len(t, l.AddedLabels, 1)
	assert.Equal(t, map[string]string{"x": "1", "y": "2"}, l.AddedLabels[0].Labels)

	l.AddPin(PinRecord{Object: obj, Field: "/spec/initImage", Image: "i:1"})
	l.AddPin(PinRecord{Object: obj, Field: "/spec/initImage", Image: "i:1", Previous: "pinned-meanwhile"})
	require.Len(t, l.Pins, 1)
	assert.Empty(t, l.Pins[0].Previous, "the first record keeps the value before the tool")

	l.AddV2Release(ReleaseRecord{Name: "everest-system", Namespace: "everest-system", Revision: 1})
	l.AddV2Release(ReleaseRecord{Name: "everest-system", Namespace: "everest-system", Revision: 2})
	require.Len(t, l.V2Releases, 1)
	assert.Equal(t, 2, l.V2Releases[0].Revision)
}

func TestLedgerStore(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().Build()
	progress := NewStore(c, ns)
	blobs := NewBlobStore(c, ns)
	workdir := t.TempDir()
	s := NewLedgerStore(blobs, progress, workdir)
	ctx := t.Context()

	_, err := s.Load(ctx)
	require.ErrorIs(t, err, ErrNoProgress)

	require.NoError(t, s.Save(ctx, &Ledger{SystemNamespaceUID: "sys"}))
	obj := kube.ObjRef{Kind: "Secret", Name: "s", UID: "s1"}
	require.NoError(t, s.Update(ctx, func(l *Ledger) error {
		l.AddStrippedFinalizers(obj, "f")
		return nil
	}))
	require.Error(t, s.Update(ctx, func(l *Ledger) error {
		l.AddStrippedFinalizers(obj, "lost")
		return errors.New("no")
	}))

	// A new store reads what the first wrote, from the cluster.
	fresh, err := NewLedgerStore(blobs, progress, "").Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"f"}, fresh.StrippedFinalizers[0].Finalizers)
	assert.Equal(t, "sys", string(fresh.SystemNamespaceUID))

	p, err := progress.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), p.Ledger.Generation)
	gens, err := blobs.generations(ctx, LedgerBlob)
	require.NoError(t, err)
	assert.Equal(t, []int64{2}, gens, "the earlier generation is pruned")

	b, err := os.ReadFile(filepath.Join(workdir, LedgerFile)) //nolint:gosec // the test's directory.
	require.NoError(t, err)
	var mirror Ledger
	require.NoError(t, json.Unmarshal(b, &mirror))
	assert.Equal(t, *fresh, mirror)
	fi, err := os.Stat(filepath.Join(workdir, LedgerFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(FileMode), fi.Mode().Perm())
}

func TestLedgerStoreNoLedger(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().Build()
	progress := NewStore(c, ns)
	_, err := progress.Update(t.Context(), func(*Progress) error { return nil })
	require.NoError(t, err)
	_, err = NewLedgerStore(NewBlobStore(c, ns), progress, "").Load(t.Context())
	require.ErrorIs(t, err, ErrNoLedger)
}
