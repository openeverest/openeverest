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

package password

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The golden files of the stored password hash, in testdata/formats, one
// per format, named after the release that introduced it. The CLI writes
// hashes through kubeconfig and servers of other versions read them, so a
// changed format gets a new file and currentFormat moves to it: an
// existing file is never edited, and every one must still verify.
const (
	currentFormat  = "testdata/formats/pbkdf2-sha256-2.0.txt"
	goldenPassword = "golden password"
)

// goldenSalt is the salt of the golden hashes: the bytes 0 to 15.
func goldenSalt() []byte {
	salt := make([]byte, SaltLength)
	for i := range salt {
		salt[i] = byte(i)
	}
	return salt
}

// TestFormatWrite checks that a hash, with the golden salt, is the current
// golden file, byte for byte.
func TestFormatWrite(t *testing.T) {
	t.Parallel()

	want, err := os.ReadFile(currentFormat)
	require.NoError(t, err)
	got, err := hash(goldenPassword, goldenSalt(), Iterations, KeyLength)
	require.NoError(t, err)
	assert.Equal(t, string(want), got+"\n")
}

// TestFormatRead checks that every golden file still verifies.
func TestFormatRead(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("testdata/formats/*.txt")
	require.NoError(t, err)
	require.Contains(t, files, filepath.FromSlash(currentFormat))
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(f) //nolint:gosec // the test's own files
			require.NoError(t, err)
			ok, _, err := Verify(strings.TrimSuffix(string(b), "\n"), goldenPassword)
			require.NoError(t, err)
			assert.True(t, ok)
		})
	}
}
