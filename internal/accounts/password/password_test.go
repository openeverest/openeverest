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
	"crypto/pbkdf2"
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashVerify(t *testing.T) {
	t.Parallel()
	encoded, err := Hash("correct horse")
	require.NoError(t, err)

	fields := strings.Split(encoded, "$")
	require.Len(t, fields, phcFields)
	assert.Equal(t, []string{"", "pbkdf2-sha256", "i=600000"}, fields[:3])
	salt, err := encoding.DecodeString(fields[3])
	require.NoError(t, err)
	assert.Len(t, salt, SaltLength)
	key, err := encoding.DecodeString(fields[4])
	require.NoError(t, err)
	assert.Len(t, key, KeyLength)
	assert.NotContains(t, fields[3]+fields[4], "=", "the salt and hash are unpadded")
	assert.True(t, IsPHC(encoded))

	ok, needsRehash, err := Verify(encoded, "correct horse")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.False(t, needsRehash)

	ok, needsRehash, err = Verify(encoded, "correct horse ")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.False(t, needsRehash)

	other, err := Hash("correct horse")
	require.NoError(t, err)
	assert.NotEqual(t, encoded, other, "every hash has its own salt")
}

func TestVerifyParameters(t *testing.T) {
	t.Parallel()
	salt16 := []byte("0123456789abcdef")
	tests := []struct {
		name        string
		iterations  int
		salt        []byte
		keyLength   int
		needsRehash bool
	}{
		{name: "fewer iterations", iterations: 1000, salt: salt16, keyLength: KeyLength, needsRehash: true},
		{name: "a shorter salt", iterations: Iterations, salt: []byte("01234567"), keyLength: KeyLength, needsRehash: true},
		{name: "a shorter key", iterations: Iterations, salt: salt16, keyLength: 16, needsRehash: true},
		{name: "more iterations", iterations: Iterations + 1, salt: salt16, keyLength: KeyLength, needsRehash: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := hash("pw", tt.salt, tt.iterations, tt.keyLength)
			require.NoError(t, err)

			ok, needsRehash, err := Verify(encoded, "pw")
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, tt.needsRehash, needsRehash)

			ok, needsRehash, err = Verify(encoded, "wrong")
			require.NoError(t, err)
			assert.False(t, ok)
			assert.False(t, needsRehash, "a wrong password never asks for a rehash")
		})
	}
}

func TestVerifyLegacy(t *testing.T) {
	t.Parallel()
	const namespaceUID = "8d6f1c2e-0000-4000-8000-000000000001"
	key, err := pbkdf2.Key(sha256.New, "v1-password", []byte(namespaceUID), LegacyIterations, KeyLength)
	require.NoError(t, err)

	assert.False(t, IsPHC(string(key)), "the raw key is a legacy hash")
	encoded := EncodeLegacy(key, []byte(namespaceUID))
	assert.True(t, IsPHC(encoded))
	assert.True(t, strings.HasPrefix(encoded, "$pbkdf2-sha256$i=4096$"), encoded)

	ok, needsRehash, err := Verify(encoded, "v1-password")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, needsRehash, "a legacy hash always needs a rehash")

	ok, _, err = Verify(encoded, "v1-passwords")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestVerifyMalformed(t *testing.T) {
	t.Parallel()
	key := encoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	salt := encoding.EncodeToString([]byte("0123456789abcdef"))
	tests := map[string]string{
		"empty":                 "",
		"not a PHC string":      "plain-text",
		"too few fields":        "$pbkdf2-sha256$i=1000$" + salt,
		"too many fields":       "$pbkdf2-sha256$i=1000$" + salt + "$" + key + "$x",
		"text before the first": "x$pbkdf2-sha256$i=1000$" + salt + "$" + key,
		"another algorithm":     "$argon2id$i=1000$" + salt + "$" + key,
		"another parameter":     "$pbkdf2-sha256$r=1000$" + salt + "$" + key,
		"two parameters":        "$pbkdf2-sha256$i=1000,r=8$" + salt + "$" + key,
		"no iteration count":    "$pbkdf2-sha256$i=$" + salt + "$" + key,
		"zero iterations":       "$pbkdf2-sha256$i=0$" + salt + "$" + key,
		"negative iterations":   "$pbkdf2-sha256$i=-1$" + salt + "$" + key,
		"a leading zero":        "$pbkdf2-sha256$i=01000$" + salt + "$" + key,
		"too many iterations":   "$pbkdf2-sha256$i=10000001$" + salt + "$" + key,
		"an empty salt":         "$pbkdf2-sha256$i=1000$$" + key,
		"a padded salt":         "$pbkdf2-sha256$i=1000$" + salt + "==$" + key,
		"a salt not in base64":  "$pbkdf2-sha256$i=1000$not*base64$" + key,
		"an empty hash":         "$pbkdf2-sha256$i=1000$" + salt + "$",
		"a short hash":          "$pbkdf2-sha256$i=1000$" + salt + "$" + encoding.EncodeToString([]byte("short")),
		"a hash not in base64":  "$pbkdf2-sha256$i=1000$" + salt + "$not*base64",
	}
	for name, encoded := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ok, needsRehash, err := Verify(encoded, "pw")
			require.ErrorIs(t, err, ErrMalformed)
			assert.False(t, ok)
			assert.False(t, needsRehash)
		})
	}
}

func TestIsPHC(t *testing.T) {
	t.Parallel()
	tests := []struct {
		stored string
		want   bool
	}{
		{stored: "$pbkdf2-sha256$i=600000$c2FsdA$a2V5", want: true},
		{stored: "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$a2V5", want: true},
		{stored: "", want: false},
		{stored: "$", want: false},
		{stored: "plain-text-password", want: false},
		{stored: "$\x00\xff raw key bytes", want: false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, IsPHC(tt.stored), "%q", tt.stored)
	}
}
