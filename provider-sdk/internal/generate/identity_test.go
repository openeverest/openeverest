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

package generate

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
)

const identityVersionsYAML = `
componentTypes:
  mongod:
    versions:
      - version: "8.0.12-4"
        image: percona/psmdb:8.0.12-4
`

// writeIdentityDefinition writes a definition directory with the given
// provider.yaml and files, keyed by their path in the directory.
func writeIdentityDefinition(t *testing.T, providerYAML string, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte(providerYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "versions.yaml"), []byte(identityVersionsYAML), 0o600))
	for name, data := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	return dir
}

// pngImage encodes a w by h PNG. With noise, its pixels are random, so it
// does not compress.
func pngImage(t *testing.T, w, h int, noise bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if noise {
		_, err := rand.Read(img.Pix)
		require.NoError(t, err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		if !noise {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = 0x33, 0x66, 0x99
		}
		img.Pix[i+3] = 0xff
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// webpHeader returns the RIFF container and VP8L header of a lossless w by h
// WebP: enough to read its dimensions, which is all generate decodes.
func webpHeader(w, h uint32) []byte {
	// The VP8L chunk: its signature byte and 14-bit dimensions, padded to an
	// even length, after its tag and its unpadded size.
	const vp8lSize = 5
	chunk := binary.LittleEndian.AppendUint32([]byte("VP8L"), vp8lSize)
	chunk = binary.LittleEndian.AppendUint32(append(chunk, 0x2f), (w-1)|(h-1)<<14)
	chunk = append(chunk, 0)

	const riffSize = 4 + 8 + vp8lSize + 1 // "WEBP" and the chunk
	riff := binary.LittleEndian.AppendUint32([]byte("RIFF"), riffSize)
	riff = append(riff, "WEBP"...)
	return append(riff, chunk...)
}

func TestAssembleCopiesIdentity(t *testing.T) {
	t.Parallel()

	icon := pngImage(t, 32, 32, false)
	cfg, err := Assemble(writeIdentityDefinition(t, `
name: test-provider
displayName: Test Provider
description: A provider for tests.
vendor: The OpenEverest Contributors
icon: assets/icon.png
components:
  engine:
    type: mongod
`, map[string][]byte{"assets/icon.png": icon}))
	require.NoError(t, err)

	spec := buildSpecMap(cfg, nil, nil, nil)
	assert.Equal(t, "Test Provider", spec["displayName"])
	assert.Equal(t, "A provider for tests.", spec["description"])
	assert.Equal(t, "The OpenEverest Contributors", spec["vendor"])
	assert.Equal(t, common.IconDataPNGPrefix+base64.StdEncoding.EncodeToString(icon), spec["iconData"])
}

func TestAssembleEncodesWebPIcon(t *testing.T) {
	t.Parallel()

	icon := webpHeader(64, 64)
	cfg, err := Assemble(writeIdentityDefinition(t, `
name: test-provider
icon: icon.webp
components:
  engine:
    type: mongod
`, map[string][]byte{"icon.webp": icon}))
	require.NoError(t, err)

	spec := buildSpecMap(cfg, nil, nil, nil)
	assert.Equal(t, common.IconDataWebPPrefix+base64.StdEncoding.EncodeToString(icon), spec["iconData"])
}

func TestAssembleResolvesIconAgainstDefinitionDirectory(t *testing.T) {
	t.Parallel()

	// An icon outside definition/, such as one at the repository root.
	root := t.TempDir()
	defDir := filepath.Join(root, "definition")
	require.NoError(t, os.MkdirAll(defDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(defDir, "provider.yaml"), []byte("name: test-provider\nicon: ../icon.png\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(defDir, "versions.yaml"), []byte(identityVersionsYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "icon.png"), pngImage(t, 16, 16, false), 0o600))

	cfg, err := Assemble(defDir)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(cfg.Identity.IconData), common.IconDataPNGPrefix))
}

func TestAssembleLeavesAbsentIdentityAbsent(t *testing.T) {
	t.Parallel()

	cfg, err := Assemble(writeIdentityDefinition(t, "name: test-provider\n", nil))
	require.NoError(t, err)

	spec := buildSpecMap(cfg, nil, nil, nil)
	for _, key := range []string{"displayName", "description", "vendor", "iconData"} {
		assert.NotContains(t, spec, key)
	}
}

func TestAssembleRejectsBadIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider string
		files    map[string][]byte
		wantErr  []string
	}{
		{
			name:     "non-square PNG",
			provider: "icon: icon.png",
			files:    map[string][]byte{"icon.png": pngImage(t, 32, 16, false)},
			wantErr:  []string{"icon.png", "32x16 pixels, but must be square"},
		},
		{
			name:     "non-square WebP",
			provider: "icon: icon.webp",
			files:    map[string][]byte{"icon.webp": webpHeader(64, 48)},
			wantErr:  []string{"icon.webp", "64x48 pixels, but must be square"},
		},
		{
			name:     "too large",
			provider: "icon: icon.png",
			files:    map[string][]byte{"icon.png": pngImage(t, 128, 128, true)},
			wantErr:  []string{"icon.png", "icon is larger than 16384 bytes", "generate does not resize icons"},
		},
		{
			name:     "SVG",
			provider: "icon: icon.svg",
			files:    map[string][]byte{"icon.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"/>`)},
			wantErr:  []string{"icon.svg", "icon is not a PNG or WebP image", "SVG is not accepted"},
		},
		{
			name:     "PNG signature without a valid header",
			provider: "icon: icon.png",
			files:    map[string][]byte{"icon.png": []byte("\x89PNG\r\n\x1a\nnot really")},
			wantErr:  []string{"icon.png", "reading its dimensions"},
		},
		{
			name:     "missing file",
			provider: "icon: missing.png",
			wantErr:  []string{"missing.png", "no such file or directory"},
		},
		{
			name:     "absolute path",
			provider: "icon: /etc/icon.png",
			wantErr:  []string{"icon /etc/icon.png: must be a path relative to the definition directory"},
		},
		{
			name:     "icon not a string",
			provider: "icon: [icon.png]",
			wantErr:  []string{"icon must be a string"},
		},
		{
			name:     "displayName too long",
			provider: "displayName: " + strings.Repeat("x", 64),
			wantErr:  []string{"displayName is 64 characters long; the Provider accepts at most 63"},
		},
		{
			name:     "description too long",
			provider: "description: " + strings.Repeat("x", 1025),
			wantErr:  []string{"description is 1025 characters long; the Provider accepts at most 1024"},
		},
		{
			name:     "vendor not a string",
			provider: "vendor: 42",
			wantErr:  []string{"vendor must be a string"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Assemble(writeIdentityDefinition(t, "name: test-provider\n"+tt.provider+"\n", tt.files))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid provider.yaml")
			for _, want := range tt.wantErr {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}
