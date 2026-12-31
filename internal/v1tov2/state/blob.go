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
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Labels and annotations of the chunks of a blob.
const (
	BlobLabel       = annotationPrefix + "blob"
	GenerationLabel = annotationPrefix + "generation"
	ChunkLabel      = annotationPrefix + "chunk"
	chunksAnno      = annotationPrefix + "chunks"
	sha256Anno      = annotationPrefix + "sha256"
	blobDataKey     = "data"
)

// Limits of a blob. A chunk stays below the 1 MiB limit of an object once
// base64-encoded with its metadata.
const (
	ChunkSize   = 700 << 10
	MaxBlobSize = 64 << 20
)

// ErrBlobCorrupt is the error of Get when a chunk is missing or the data
// doesn't match its hash.
var ErrBlobCorrupt = errors.New("the blob is incomplete or corrupt")

// BlobRef references one generation of a blob. The progress record holds
// the reference of the current generation.
type BlobRef struct {
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
	// SHA256 is the hash of the compressed data, Size its length and Chunks
	// the number of Secrets it is split into.
	SHA256 string `json:"sha256"`
	Chunks int    `json:"chunks"`
	Size   int64  `json:"size"`
}

// IsZero reports whether r references nothing.
func (r BlobRef) IsZero() bool { return r.Name == "" }

// BlobStore keeps blobs, gzipped and split into Secrets of at most
// ChunkSize, in a namespace. Secrets are used even for data that isn't
// secret, so that there is one code path and one set of permissions.
type BlobStore struct {
	c         client.Client
	namespace string
}

// NewBlobStore returns the blob store of namespace, the system namespace.
func NewBlobStore(c client.Client, namespace string) *BlobStore {
	return &BlobStore{c: c, namespace: namespace}
}

// ChunkName returns the name of the Secret of chunk i of generation g of
// the blob name.
func ChunkName(name string, g int64, i int) string {
	return fmt.Sprintf("openeverest-v1-to-v2-%s-%d-%d", name, g, i)
}

// Put writes data as a new generation of the blob name and returns its
// reference. The earlier generations stay until Prune: the caller swaps the
// reference in the progress record first, so that a crash never leaves the
// record pointing at a deleted generation.
func (b *BlobStore) Put(ctx context.Context, name string, data []byte) (BlobRef, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		return BlobRef{}, fmt.Errorf("compress blob %s: %w", name, err)
	}
	if err := zw.Close(); err != nil {
		return BlobRef{}, fmt.Errorf("compress blob %s: %w", name, err)
	}
	z := buf.Bytes()
	if len(z) > MaxBlobSize {
		return BlobRef{}, fmt.Errorf("blob %s is %d MiB compressed, above the limit of %d MiB of what the tool keeps in the cluster",
			name, len(z)>>20, MaxBlobSize>>20,
		)
	}
	gens, err := b.generations(ctx, name)
	if err != nil {
		return BlobRef{}, err
	}
	g := int64(1)
	for _, have := range gens {
		g = max(g, have+1)
	}
	sum := sha256.Sum256(z)
	ref := BlobRef{
		Name:       name,
		Generation: g,
		SHA256:     hex.EncodeToString(sum[:]),
		Chunks:     max(1, (len(z)+ChunkSize-1)/ChunkSize),
		Size:       int64(len(z)),
	}
	for i := range ref.Chunks {
		chunk := z[min(i*ChunkSize, len(z)):min((i+1)*ChunkSize, len(z))]
		s := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: b.namespace,
				Name:      ChunkName(name, g, i),
				Labels: map[string]string{
					ManagedByLabel:  ManagedBy,
					BlobLabel:       name,
					GenerationLabel: strconv.FormatInt(g, 10),
					ChunkLabel:      strconv.Itoa(i),
				},
				Annotations: map[string]string{
					chunksAnno: strconv.Itoa(ref.Chunks),
					sha256Anno: ref.SHA256,
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{blobDataKey: chunk},
		}
		if err := b.c.Create(ctx, s); err != nil {
			return BlobRef{}, fmt.Errorf("write chunk %d of blob %s: %w", i, name, err)
		}
	}
	return ref, nil
}

// Get returns the data of the blob generation ref references, after
// checking its chunks and its hash. The error wraps ErrBlobCorrupt when a
// chunk is missing or the data doesn't match.
func (b *BlobStore) Get(ctx context.Context, ref BlobRef) ([]byte, error) {
	if ref.IsZero() {
		return nil, errors.New("no blob referenced")
	}
	var z []byte
	for i := range ref.Chunks {
		s := &corev1.Secret{}
		key := types.NamespacedName{Namespace: b.namespace, Name: ChunkName(ref.Name, ref.Generation, i)}
		if err := b.c.Get(ctx, key, s); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%w: blob %s generation %d has no chunk %d", ErrBlobCorrupt, ref.Name, ref.Generation, i)
			}
			return nil, fmt.Errorf("read chunk %d of blob %s: %w", i, ref.Name, err)
		}
		if s.Annotations[sha256Anno] != ref.SHA256 {
			return nil, fmt.Errorf("%w: chunk %d of blob %s is of another write", ErrBlobCorrupt, i, ref.Name)
		}
		z = append(z, s.Data[blobDataKey]...)
	}
	sum := sha256.Sum256(z)
	if int64(len(z)) != ref.Size || hex.EncodeToString(sum[:]) != ref.SHA256 {
		return nil, fmt.Errorf("%w: blob %s generation %d doesn't match its sha256", ErrBlobCorrupt, ref.Name, ref.Generation)
	}
	zr, err := gzip.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil, fmt.Errorf("%w: blob %s: %w", ErrBlobCorrupt, ref.Name, err)
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%w: blob %s: %w", ErrBlobCorrupt, ref.Name, err)
	}
	return data, nil
}

// Prune deletes every generation of the blob ref.Name but ref's.
func (b *BlobStore) Prune(ctx context.Context, ref BlobRef) error {
	return b.deleteWhere(ctx, ref.Name, func(g int64) bool { return g != ref.Generation })
}

// Delete deletes every generation of the blob name.
func (b *BlobStore) Delete(ctx context.Context, name string) error {
	return b.deleteWhere(ctx, name, func(int64) bool { return true })
}

func (b *BlobStore) deleteWhere(ctx context.Context, name string, del func(int64) bool) error {
	l, err := b.chunks(ctx, name)
	if err != nil {
		return err
	}
	for i := range l {
		s := &l[i]
		g, _ := strconv.ParseInt(s.Labels[GenerationLabel], 10, 64)
		if !del(g) {
			continue
		}
		uid := s.UID
		if err := b.c.Delete(ctx, s, client.Preconditions{UID: &uid}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete Secret %s of blob %s: %w", s.Name, name, err)
		}
	}
	return nil
}

func (b *BlobStore) chunks(ctx context.Context, name string) ([]corev1.Secret, error) {
	var l corev1.SecretList
	if err := b.c.List(ctx, &l, client.InNamespace(b.namespace), client.MatchingLabels{BlobLabel: name, ManagedByLabel: ManagedBy}); err != nil {
		return nil, fmt.Errorf("list the Secrets of blob %s: %w", name, err)
	}
	return l.Items, nil
}

func (b *BlobStore) generations(ctx context.Context, name string) ([]int64, error) {
	l, err := b.chunks(ctx, name)
	if err != nil {
		return nil, err
	}
	gens := make([]int64, 0, len(l))
	for i := range l {
		if g, err := strconv.ParseInt(l[i].Labels[GenerationLabel], 10, 64); err == nil {
			gens = append(gens, g)
		}
	}
	return gens, nil
}
