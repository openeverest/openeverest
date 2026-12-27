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

// Package password hashes the passwords of built-in accounts and verifies
// them. The API server and the CLI, which writes accounts through the
// kubeconfig, both use it, so every hash is computed the same way.
//
// A hash is stored as a PHC string
// (https://github.com/P-H-C/phc-string-format/blob/master/phc-sf-spec.md):
//
//	$pbkdf2-sha256$i=600000$<salt>$<hash>
//
// with the salt and the hash in unpadded standard base64. The string says
// how the hash was computed, so the parameters can change: Verify reports
// a hash computed with weaker ones than Hash uses, and the caller stores a
// new hash once the password is known to be right.
package password

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// Algorithm is the PHC identifier of the hash function.
	Algorithm = "pbkdf2-sha256"
	// Iterations is the PBKDF2 iteration count of new hashes: OWASP's
	// recommendation for PBKDF2-HMAC-SHA256.
	//
	// hack/bench-login.sh measured a login (BenchmarkLogin: the
	// verification and the signing of the session token) on an arm64 core
	// with SHA-256 instructions (Apple M5 Pro, Docker Desktop), in three
	// runs of ten operations, on a busy host:
	//
	//	CPU limit  hashing slots  concurrent logins  mean latency of a login
	//	none       1              1                  51 ms (on the host)
	//	200m       1              1                  280-520 ms
	//	200m       1              2                  400-540 ms (slowest 1.0 s)
	//	200m       1              4                  740-870 ms (slowest 2.0 s)
	//	200m       2              2                  640-770 ms (slowest 1.0 s)
	//	200m       2              4                  930-1350 ms (slowest 2.0 s)
	//
	// One login at the chart's limit of 200m stays well under a second,
	// so the count stays at OWASP's. A second hashing slot only splits the
	// same fifth of a CPU, which makes concurrent logins slower on average
	// without serving more of them, so PASSWORD_HASH_CONCURRENCY defaults
	// to 1. A core without SHA-256 instructions takes longer for a hash;
	// raise the server's CPU limit with the concurrency.
	Iterations = 600_000
	// SaltLength is the length in bytes of the random salt of a new hash.
	SaltLength = 16
	// KeyLength is the length in bytes of a new hash: SHA-256's output.
	KeyLength = 32

	// LegacyIterations is the iteration count of a legacy hash: the raw
	// key, without parameters, that v1 and the v2 pre-releases stored,
	// salted with the UID of the namespace.
	LegacyIterations = 4096

	// maxIterations bounds the iteration count Verify accepts, so that a
	// corrupted or crafted hash cannot keep a login busy for minutes.
	maxIterations = 10_000_000
	// minKeyLength and maxKeyLength bound the length of the hash Verify
	// accepts.
	minKeyLength = 16
	maxKeyLength = 64
	// iterationsParam names the iteration count in the PHC string.
	iterationsParam = "i"
	// phcFields is the number of fields of a PHC string split at "$": an
	// empty one, the algorithm, the parameters, the salt and the hash.
	phcFields = 5
)

// ErrMalformed is returned for a stored value that is not a PHC string
// this package can verify.
var ErrMalformed = errors.New("malformed password hash")

// encoding is the base64 encoding of the salt and hash of a PHC string.
var encoding = base64.RawStdEncoding //nolint:gochecknoglobals // an alias of a constant encoding.

// Hash returns the PHC string of password, with a new random salt and the
// current parameters.
func Hash(password string) (string, error) {
	salt := make([]byte, SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate a salt: %w", err)
	}
	return hash(password, salt, Iterations, KeyLength)
}

// Verify reports whether password matches encoded, a PHC string, comparing
// the hashes in constant time. needsRehash is true when encoded was
// computed with parameters below the current ones, so the caller should
// store a new Hash of the password; it is false when ok is.
func Verify(encoded, password string) (ok, needsRehash bool, err error) { //nolint:nonamedreturns // the names tell the two booleans apart
	p, err := parse(encoded)
	if err != nil {
		return false, false, err
	}
	key, err := pbkdf2.Key(sha256.New, password, p.salt, p.iterations, len(p.key))
	if err != nil {
		return false, false, fmt.Errorf("compute the hash: %w", err)
	}
	if subtle.ConstantTimeCompare(key, p.key) != 1 {
		return false, false, nil
	}
	return true, p.iterations < Iterations || len(p.salt) < SaltLength || len(p.key) < KeyLength, nil
}

// EncodeLegacy returns the PHC string of a legacy hash: key, the raw
// PBKDF2-SHA256 key at LegacyIterations, salted with salt, the UID of the
// namespace it was computed in. The string carries the salt, so it
// verifies wherever it is stored, and always needs a rehash.
func EncodeLegacy(key, salt []byte) string {
	return encode(LegacyIterations, salt, key)
}

// IsPHC reports whether stored is a PHC string rather than a legacy hash:
// a "$" followed only by characters PHC strings use. A legacy hash is 32
// random bytes, which practically never are all such characters.
func IsPHC(stored string) bool {
	if len(stored) < 2 || stored[0] != '$' {
		return false
	}
	for _, c := range []byte(stored) {
		if !isPHCChar(c) {
			return false
		}
	}
	return true
}

func isPHCChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	default:
		return strings.IndexByte("$=,+/.-", c) >= 0
	}
}

func hash(password string, salt []byte, iterations, keyLength int) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, keyLength)
	if err != nil {
		return "", fmt.Errorf("compute the hash: %w", err)
	}
	return encode(iterations, salt, key), nil
}

func encode(iterations int, salt, key []byte) string {
	return fmt.Sprintf("$%s$%s=%d$%s$%s", Algorithm, iterationsParam, iterations, encoding.EncodeToString(salt), encoding.EncodeToString(key))
}

// params are the parameters, salt and key of a PHC string.
type params struct {
	iterations int
	salt       []byte
	key        []byte
}

func parse(encoded string) (params, error) {
	fields := strings.Split(encoded, "$")
	if len(fields) != phcFields || fields[0] != "" {
		return params{}, fmt.Errorf("%w: want $%s$%s=<iterations>$<salt>$<hash>", ErrMalformed, Algorithm, iterationsParam)
	}
	if fields[1] != Algorithm {
		return params{}, fmt.Errorf("%w: unsupported algorithm %q", ErrMalformed, fields[1])
	}
	iterations, err := parseIterations(fields[2])
	if err != nil {
		return params{}, err
	}
	salt, err := encoding.DecodeString(fields[3])
	if err != nil || len(salt) == 0 {
		return params{}, fmt.Errorf("%w: the salt is not unpadded base64", ErrMalformed)
	}
	key, err := encoding.DecodeString(fields[4])
	if err != nil || len(key) < minKeyLength || len(key) > maxKeyLength {
		return params{}, fmt.Errorf("%w: the hash is not %d to %d bytes of unpadded base64", ErrMalformed, minKeyLength, maxKeyLength)
	}
	return params{iterations: iterations, salt: salt, key: key}, nil
}

// parseIterations parses the parameters of a PHC string, which must be
// the iteration count alone.
func parseIterations(field string) (int, error) {
	name, value, ok := strings.Cut(field, "=")
	if !ok || name != iterationsParam {
		return 0, fmt.Errorf("%w: the parameters must be %s=<iterations>", ErrMalformed, iterationsParam)
	}
	// A leading zero or sign is not the decimal form PHC strings use.
	iterations, err := strconv.Atoi(value)
	if err != nil || strconv.Itoa(iterations) != value || iterations < 1 || iterations > maxIterations {
		return 0, fmt.Errorf("%w: the iteration count must be a decimal from 1 to %d", ErrMalformed, maxIterations)
	}
	return iterations, nil
}
