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

package framework

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

// LoadImages loads the images of archive, as docker save writes it, into
// every node of the cluster, so that pods run them without a registry.
func (c *Cluster) LoadImages(ctx context.Context, archive string) error {
	images, err := ArchiveImages(archive)
	if err != nil {
		return err
	}
	Logf("loading %v into %s", images, c)
	if c.provider == ProviderKind {
		_, err = Run(ctx, "kind", "load", "image-archive", archive, "--name", c.Name)
	} else {
		_, err = Run(ctx, "k3d", "image", "import", "--cluster", c.Name, archive)
	}
	return err
}

// ArchiveImages returns the images an archive docker save wrote holds: the
// tags its manifest.json lists, sorted.
func ArchiveImages(archive string) ([]string, error) {
	f, err := os.Open(archive) //nolint:gosec // the archive the run names.
	if err != nil {
		return nil, fmt.Errorf("open the image archive: %w", err)
	}
	defer f.Close() //nolint:errcheck // read only.
	return archiveImages(f)
}

func archiveImages(r io.Reader) ([]string, error) {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the image archive has no manifest.json: not one docker save wrote")
		}
		if err != nil {
			return nil, fmt.Errorf("read the image archive: %w", err)
		}
		if h.Name != "manifest.json" {
			continue
		}
		var manifest []struct {
			RepoTags []string `json:"RepoTags"` //nolint:tagliatelle // docker save's format.
		}
		if err := json.NewDecoder(tr).Decode(&manifest); err != nil {
			return nil, fmt.Errorf("decode the image archive's manifest.json: %w", err)
		}
		var out []string
		for _, m := range manifest {
			out = append(out, m.RepoTags...)
		}
		if len(out) == 0 {
			return nil, errors.New("the image archive's manifest.json names no image")
		}
		slices.Sort(out)
		return out, nil
	}
}
