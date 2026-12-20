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
	"crypto/rand"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
)

func random(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}

func TestBlobRoundTrip(t *testing.T) {
	t.Parallel()
	c := kubetest.Client(t, kubetest.Config(t))
	ns := kubetest.Namespace(t, c)
	b := NewBlobStore(c, ns)

	testCases := []struct {
		name       string
		data       []byte
		wantChunks int
	}{
		{name: "empty", data: []byte{}, wantChunks: 1},
		{name: "one", data: []byte(strings.Repeat("compressible ", 100_000)), wantChunks: 1},
		// Random data doesn't compress: 3.2 MiB is 5 chunks of 700 KiB.
		{name: "five", data: random(t, 3_300_000), wantChunks: 5},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ref, err := b.Put(t.Context(), tc.name, tc.data)
			require.NoError(t, err)
			assert.Equal(t, tc.wantChunks, ref.Chunks)
			assert.Equal(t, int64(1), ref.Generation)

			got, err := b.Get(t.Context(), ref)
			require.NoError(t, err)
			assert.Len(t, got, len(tc.data))
			assert.Equal(t, tc.data, got)

			var l corev1.SecretList
			require.NoError(t, c.List(t.Context(), &l, client.InNamespace(ns), client.MatchingLabels{BlobLabel: tc.name}))
			assert.Len(t, l.Items, tc.wantChunks)
			for _, s := range l.Items {
				assert.Equal(t, ManagedBy, s.Labels[ManagedByLabel])
				assert.Equal(t, fmt.Sprint(tc.wantChunks), s.Annotations[chunksAnno])
			}
		})
	}
}

func TestBlobGenerations(t *testing.T) {
	t.Parallel()
	c := kubetest.Client(t, kubetest.Config(t))
	ns := kubetest.Namespace(t, c)
	b := NewBlobStore(c, ns)
	ctx := t.Context()

	r1, err := b.Put(ctx, "export", []byte("one"))
	require.NoError(t, err)
	r2, err := b.Put(ctx, "export", []byte("two"))
	require.NoError(t, err)
	assert.Equal(t, int64(2), r2.Generation)

	got, err := b.Get(ctx, r1)
	require.NoError(t, err, "a generation stays until pruned")
	assert.Equal(t, "one", string(got))

	require.NoError(t, b.Prune(ctx, r2))
	_, err = b.Get(ctx, r1)
	require.ErrorIs(t, err, ErrBlobCorrupt)
	got, err = b.Get(ctx, r2)
	require.NoError(t, err)
	assert.Equal(t, "two", string(got))

	require.NoError(t, b.Delete(ctx, "export"))
	_, err = b.Get(ctx, r2)
	require.ErrorIs(t, err, ErrBlobCorrupt)
}

func TestBlobCorrupt(t *testing.T) {
	t.Parallel()
	c := kubetest.Client(t, kubetest.Config(t))
	ns := kubetest.Namespace(t, c)
	b := NewBlobStore(c, ns)
	ctx := t.Context()

	ref, err := b.Put(ctx, "ledger", random(t, 1_500_000))
	require.NoError(t, err)
	require.Equal(t, 3, ref.Chunks)

	s := &corev1.Secret{}
	key := client.ObjectKey{Namespace: ns, Name: ChunkName("ledger", ref.Generation, 1)}
	require.NoError(t, c.Get(ctx, key, s))
	s.Data[blobDataKey][10] ^= 0xff
	require.NoError(t, c.Update(ctx, s))
	_, err = b.Get(ctx, ref)
	require.ErrorIs(t, err, ErrBlobCorrupt)
	assert.Contains(t, err.Error(), "doesn't match its sha256")

	require.NoError(t, c.Delete(ctx, s))
	_, err = b.Get(ctx, ref)
	require.ErrorIs(t, err, ErrBlobCorrupt)
	assert.Contains(t, err.Error(), "has no chunk 1")
}

func TestBlobTooBig(t *testing.T) {
	t.Parallel()

	b := NewBlobStore(fake.NewClientBuilder().Build(), ns)
	_, err := b.Put(t.Context(), "export", random(t, MaxBlobSize+1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "above the limit of 64 MiB")
}
