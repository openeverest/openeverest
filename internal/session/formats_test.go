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

package session

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestJWTFormatRead checks that the server still reads every golden JWT key
// Secret that internal/kubernetes pins (TestJWTFormatWrite): its private
// key, as the server loads it, and its public key, which matches it.
func TestJWTFormatRead(t *testing.T) {
	t.Parallel()

	dirs, err := filepath.Glob("../kubernetes/testdata/formats/jwt-*")
	require.NoError(t, err)
	require.NotEmpty(t, dirs)
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			private, err := os.ReadFile(filepath.Join(dir, "id_rsa")) //nolint:gosec // the test's own files
			require.NoError(t, err)
			key, err := ParsePrivateKeyPEM(private)
			require.NoError(t, err)

			public, err := os.ReadFile(filepath.Join(dir, "id_rsa.pub")) //nolint:gosec // the test's own files
			require.NoError(t, err)
			block, _ := pem.Decode(public)
			require.NotNil(t, block)
			pub, err := x509.ParsePKCS1PublicKey(block.Bytes)
			require.NoError(t, err)
			assert.True(t, key.PublicKey.Equal(pub), "the public key is the private key's")
		})
	}
}
