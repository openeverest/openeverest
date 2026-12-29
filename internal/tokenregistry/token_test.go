// everest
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

package tokenregistry

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// flipLastChar replaces the last character of a token with another base62
// character, which breaks its checksum.
func flipLastChar(s string) string {
	last := s[len(s)-1]
	repl := byte('0')
	if last == '0' {
		repl = '1'
	}
	return s[:len(s)-1] + string(repl)
}

func TestNewPlaintext(t *testing.T) {
	t.Parallel()

	tests := []struct {
		typ    Type
		prefix string
	}{
		{typ: TypeRefresh, prefix: "openeverest_rt_"},
		{typ: TypePAT, prefix: "openeverest_pat_"},
	}
	for _, tt := range tests {
		t.Run(string(tt.typ), func(t *testing.T) {
			t.Parallel()
			for range 100 {
				plaintext, id, body, err := newPlaintext(tt.typ)
				require.NoError(t, err)

				require.True(t, strings.HasPrefix(plaintext, tt.prefix))
				rest := strings.TrimPrefix(plaintext, tt.prefix)
				require.Len(t, rest, idLength+1+secretLength+checksumLength)
				assert.Equal(t, body, rest[:len(rest)-checksumLength])
				assert.Equal(t, id+"_", body[:idLength+1])
				assert.Equal(t, checksum(body), rest[len(rest)-checksumLength:])

				gotType, gotID, gotBody, err := parsePlaintext(plaintext)
				require.NoError(t, err)
				assert.Equal(t, tt.typ, gotType)
				assert.Equal(t, id, gotID)
				assert.Equal(t, body, gotBody)
			}
		})
	}

	t.Run("unknown type", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := newPlaintext(Type("bogus"))
		require.Error(t, err)
	})
}

func TestParsePlaintextRejects(t *testing.T) {
	t.Parallel()

	valid, _, body, err := newPlaintext(TypeRefresh)
	require.NoError(t, err)
	id := body[:idLength]
	secret := body[idLength+1:]

	tests := []struct {
		name  string
		token string
	}{
		{name: "empty", token: ""},
		{name: "prefix only", token: "openeverest_rt_"},
		{name: "old everest_ prefix", token: strings.TrimPrefix(valid, "open")},
		{name: "unknown prefix", token: "openeverest_xx_" + strings.TrimPrefix(valid, "openeverest_rt_")},
		{name: "bad checksum", token: flipLastChar(valid)},
		{name: "missing checksum", token: "openeverest_rt_" + body},
		{name: "extra character", token: valid + "0"},
		{name: "truncated", token: valid[:len(valid)-1]},
		{name: "uppercase id", token: "openeverest_rt_" + strings.ToUpper(id) + "_" + secret + checksum(strings.ToUpper(id)+"_"+secret)},
		{name: "no separator", token: "openeverest_rt_" + id + "0" + secret + checksum(id+"0"+secret)},
		{name: "non-base62 secret", token: "openeverest_rt_" + id + "_" + "-" + secret[1:] + checksum(id+"_-"+secret[1:])},
		{name: "tampered secret", token: "openeverest_rt_" + id + "_" + flipLastChar(secret) + checksum(body)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := parsePlaintext(tt.token)
			assert.ErrorIs(t, err, ErrInvalidToken, "token: %q", tt.token)
		})
	}
}

func TestChecksum(t *testing.T) {
	t.Parallel()

	// Expected values are CRC32 (IEEE) in base62, as computed by an
	// independent implementation (Python's zlib.crc32).
	tests := []struct {
		in   string
		want string
	}{
		{in: "", want: "000000"},
		// CRC32 of "123456789" is 0xCBF43926, the standard check value.
		{in: "123456789", want: "3jZRME"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got := checksum(tt.in)
			assert.Equal(t, tt.want, got)
			assert.Len(t, got, checksumLength)
		})
	}

	t.Run("largest value fits the width", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "4gfFC3", encodeUint32Base62(^uint32(0)))
	})
}
