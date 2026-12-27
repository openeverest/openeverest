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

// Package tokenregistry provides a registry for opaque, server-side API tokens
// (refresh tokens and, in a later phase, personal access tokens).
package tokenregistry

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"math/big"
	"strings"

	"github.com/google/uuid"
)

// Type is the type of an opaque API token.
type Type string

const (
	// TypeRefresh is a session refresh token.
	TypeRefresh Type = "refresh"
	// TypePAT is a personal access token (reserved for a later phase).
	TypePAT Type = "pat"

	refreshTokenPrefix = "openeverest_rt_"
	patTokenPrefix     = "openeverest_pat_"

	// secretEntropyBytes is the amount of CSPRNG randomness in the secret part of a token (256 bits).
	secretEntropyBytes = 32
	// idLength is the length of the record ID: a UUID in lowercase hex, without dashes.
	idLength = 32
	// secretLength is the length of the base62 secret: 62^43 > 2^256.
	secretLength = 43
	// checksumLength is the length of the base62 CRC32 checksum: 62^6 > 2^32.
	checksumLength = 6
)

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// prefix returns the plaintext token prefix for the token type.
func (t Type) prefix() (string, error) {
	switch t {
	case TypeRefresh:
		return refreshTokenPrefix, nil
	case TypePAT:
		return patTokenPrefix, nil
	}
	return "", fmt.Errorf("unknown token type: %q", t)
}

// newPlaintext generates a new plaintext token of the given type and returns
// it with its record ID and its body.
//
// The format is <prefix><body><checksum>, where the body is <id>_<secret>:
//   - the ID (32 lowercase hex characters) is embedded for O(1) registry lookup;
//   - the secret is 256 bits of CSPRNG randomness in base62, padded to 43 characters;
//   - the checksum is the CRC32 (IEEE) of the body in base62, padded to 6 characters,
//     so a scanner or the server can tell a token from a random string offline.
//
// The prefix is left out of the checksum and of the stored hash, so the prefix
// can change without invalidating stored tokens.
func newPlaintext(t Type) (string, string, string, error) {
	prefix, err := t.prefix()
	if err != nil {
		return "", "", "", err
	}
	// uuid without dashes: a valid Kubernetes Secret data key and underscore-free.
	id := strings.ReplaceAll(uuid.New().String(), "-", "")

	buf := make([]byte, secretEntropyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("failed to generate token randomness: %w", err)
	}
	body := id + "_" + encodeBase62(buf, secretLength)
	return prefix + body + checksum(body), id, body, nil
}

// parsePlaintext returns the token type, the record ID and the body of a
// plaintext token. It checks the format and the checksum, so a malformed or
// mistyped token is rejected before any lookup.
func parsePlaintext(plaintext string) (Type, string, string, error) {
	var t Type
	var rest string
	switch {
	case strings.HasPrefix(plaintext, refreshTokenPrefix):
		t, rest = TypeRefresh, strings.TrimPrefix(plaintext, refreshTokenPrefix)
	case strings.HasPrefix(plaintext, patTokenPrefix):
		t, rest = TypePAT, strings.TrimPrefix(plaintext, patTokenPrefix)
	default:
		return "", "", "", ErrInvalidToken
	}
	if len(rest) != idLength+1+secretLength+checksumLength {
		return "", "", "", ErrInvalidToken
	}
	body, sum := rest[:len(rest)-checksumLength], rest[len(rest)-checksumLength:]
	id, secret, found := strings.Cut(body, "_")
	if !found || len(id) != idLength || !isLowerHex(id) || !isBase62(secret) || !isBase62(sum) {
		return "", "", "", ErrInvalidToken
	}
	if sum != checksum(body) {
		return "", "", "", ErrInvalidToken
	}
	return t, id, body, nil
}

// checksum returns the CRC32 (IEEE) of s in base62, padded to checksumLength.
func checksum(s string) string {
	return encodeUint32Base62(crc32.ChecksumIEEE([]byte(s)))
}

// hashBody returns the at-rest representation of a token: the SHA-256 of its
// body, <id>_<secret>, without the prefix and the checksum.
// A fast hash is acceptable because the secret part is high-entropy randomness,
// not a low-entropy password.
func hashBody(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func encodeUint32Base62(v uint32) string {
	return encodeBase62(big.NewInt(int64(v)).Bytes(), checksumLength)
}

// encodeBase62 encodes b in base62, left-padded with zeros to width characters.
func encodeBase62(b []byte, width int) string {
	num := (&big.Int{}).SetBytes(b)
	base := big.NewInt(int64(len(base62Alphabet)))
	rem := &big.Int{}
	out := make([]byte, 0, width)
	for num.Sign() > 0 {
		num.DivMod(num, base, rem)
		out = append(out, base62Alphabet[rem.Int64()])
	}
	for len(out) < width {
		out = append(out, base62Alphabet[0])
	}
	// reverse
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

func isLowerHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isBase62(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune(base62Alphabet, c) {
			return false
		}
	}
	return s != ""
}
