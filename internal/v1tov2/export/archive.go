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

package export

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// Archive returns e as a tar archive, the form the cluster keeps it in.
// The archive of an export is always the same bytes.
func (e *Export) Archive() ([]byte, error) {
	manifest, err := json.MarshalIndent(e.Manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the export's manifest: %w", err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: state.FileMode, Size: int64(len(data)), ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatPAX,
		}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := add(ManifestFile, append(manifest, '\n')); err != nil {
		return nil, fmt.Errorf("archive the export: %w", err)
	}
	paths := make([]string, 0, len(e.Files))
	for p := range e.Files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		if err := add(p, e.Files[p]); err != nil {
			return nil, fmt.Errorf("archive the export: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("archive the export: %w", err)
	}
	return buf.Bytes(), nil
}

// FromArchive reads an export from its archive, a tar, gzipped or not,
// and checks it against its manifest.
func FromArchive(data []byte) (*Export, error) {
	var r io.Reader = bytes.NewReader(data)
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		zr, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("read the export's archive: %w", err)
		}
		defer zr.Close() //nolint:errcheck // read-only.
		r = zr
	}
	tr := tar.NewReader(r)
	e := &Export{Files: make(map[string][]byte)}
	manifest := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the export's archive: %w", err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("read the export's archive: %w", err)
		}
		if h.Name == ManifestFile {
			if err := json.Unmarshal(b, &e.Manifest); err != nil {
				return nil, fmt.Errorf("decode the export's manifest: %w", err)
			}
			manifest = true
			continue
		}
		e.Files[h.Name] = b
	}
	if !manifest {
		return nil, fmt.Errorf("%w: the archive has no %s", ErrMismatch, ManifestFile)
	}
	return e, e.Verify()
}

// Store saves the archive of e as the export blob of the cluster, and
// records it in the progress record.
func Store(ctx context.Context, blobs *state.BlobStore, progress *state.Store, e *Export) (state.BlobRef, error) {
	data, err := e.Archive()
	if err != nil {
		return state.BlobRef{}, err
	}
	return state.SaveBlob(ctx, blobs, progress, state.ExportBlob, data, func(p *state.Progress) *state.BlobRef { return &p.Export })
}

// Load reads the export the progress record references from the cluster.
// The error wraps state.ErrNoProgress when no migration has started, and
// fs.ErrNotExist when prepare hasn't stored one.
func Load(ctx context.Context, blobs *state.BlobStore, progress *state.Store) (*Export, error) {
	p, err := progress.Load(ctx)
	if err != nil {
		return nil, err
	}
	if p.Export.IsZero() {
		return nil, fmt.Errorf("the cluster holds no export: %w", fs.ErrNotExist)
	}
	data, err := blobs.Get(ctx, p.Export)
	if err != nil {
		return nil, fmt.Errorf("read the export from the cluster: %w", err)
	}
	return FromArchive(data)
}

// Read reads the export from the work directory and from the cluster. When
// both exist, they must be the same export; when only one does, it is
// that one. The error wraps ErrMismatch when they differ, and
// fs.ErrNotExist when neither exists.
func Read(ctx context.Context, blobs *state.BlobStore, progress *state.Store, workdir string) (*Export, error) {
	local, lerr := ReadDir(filepath.Join(workdir, Dir))
	if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return nil, lerr
	}
	stored, serr := Load(ctx, blobs, progress)
	if serr != nil && !errors.Is(serr, fs.ErrNotExist) && !errors.Is(serr, state.ErrNoProgress) {
		return nil, serr
	}
	switch {
	case local != nil && stored != nil:
		if !local.Equal(stored) {
			return nil, fmt.Errorf("%w: the export in %s differs from the one in the cluster", ErrMismatch, workdir)
		}
		return stored, nil
	case stored != nil:
		return stored, nil
	case local != nil:
		return local, nil
	default:
		return nil, fmt.Errorf("no export in %s or in the cluster: %w", workdir, fs.ErrNotExist)
	}
}
