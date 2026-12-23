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

package v1alpha1_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
)

func TestIconDataMaxLength(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 21871, common.IconDataMaxLength)
	assert.Len(t, base64.StdEncoding.EncodeToString(make([]byte, common.IconDataMaxBytes)), common.IconDataMaxLength-len(common.IconDataWebPPrefix))
}

func TestIconDataFromImage(t *testing.T) {
	t.Parallel()

	png := func(size int) []byte {
		return append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, size-8)...)
	}
	webp := func(size int) []byte {
		return append([]byte("RIFF\x00\x00\x00\x00WEBPVP8L"), make([]byte, size-16)...)
	}
	tests := []struct {
		name       string
		image      []byte
		wantPrefix string
		wantErr    error
	}{
		{name: "PNG", image: png(100), wantPrefix: common.IconDataPNGPrefix},
		{name: "WebP", image: webp(100), wantPrefix: common.IconDataWebPPrefix},
		{name: "PNG of 16 KiB", image: png(common.IconDataMaxBytes), wantPrefix: common.IconDataPNGPrefix},
		{name: "WebP of 16 KiB", image: webp(common.IconDataMaxBytes), wantPrefix: common.IconDataWebPPrefix},
		{name: "PNG over 16 KiB", image: png(common.IconDataMaxBytes + 1), wantErr: common.ErrIconTooLarge},
		{name: "WebP over 16 KiB", image: webp(common.IconDataMaxBytes + 1), wantErr: common.ErrIconTooLarge},
		{name: "SVG", image: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), wantErr: common.ErrIconFormat},
		{name: "JPEG", image: []byte("\xff\xd8\xff\xe0\x00\x10JFIF"), wantErr: common.ErrIconFormat},
		{name: "RIFF but not WebP", image: []byte("RIFF\x00\x00\x00\x00WAVEfmt "), wantErr: common.ErrIconFormat},
		{name: "empty", image: nil, wantErr: common.ErrIconFormat},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			icon, err := common.IconDataFromImage(tt.image)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, icon)
				return
			}
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(string(icon), tt.wantPrefix), "prefix of %.40s", icon)
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(string(icon), tt.wantPrefix))
			require.NoError(t, err)
			assert.True(t, bytes.Equal(tt.image, decoded))
			assert.LessOrEqual(t, len(icon), common.IconDataMaxLength)
		})
	}
}
