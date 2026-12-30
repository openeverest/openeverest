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
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func imageArchive(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for name, data := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}))
		_, err := tw.Write([]byte(data))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	return &b
}

func TestArchiveImages(t *testing.T) {
	t.Parallel()
	got, err := archiveImages(imageArchive(t, map[string]string{
		"blobs/sha256/0123": "{}",
		"manifest.json": `[{"Config":"blobs/sha256/0123","RepoTags":["ghcr.io/openeverest/openeverest:0.0.0-e2e"]},` +
			`{"Config":"blobs/sha256/4567","RepoTags":["a/controller:1","a/controller:2"]}]`,
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"a/controller:1", "a/controller:2", "ghcr.io/openeverest/openeverest:0.0.0-e2e"}, got)

	_, err = archiveImages(imageArchive(t, map[string]string{"index.json": "{}"}))
	require.ErrorContains(t, err, "no manifest.json")

	_, err = archiveImages(imageArchive(t, map[string]string{"manifest.json": `[{"Config":"x"}]`}))
	require.ErrorContains(t, err, "names no image")
}
