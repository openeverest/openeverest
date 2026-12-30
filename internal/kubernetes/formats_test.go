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

package kubernetes

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
)

// The golden files of the formats the CLI writes through kubeconfig and
// servers of other versions read, in testdata/formats, one per format,
// named after the release that introduced it. A changed format gets a new
// file and the current* constant moves to it: an existing file is never
// edited, and every one must still read.
const (
	// currentAccountsFormat is the users.yaml of the accounts Secret.
	currentAccountsFormat = "testdata/formats/accounts-2.0.yaml"
	// currentJWTFormat holds the data of the JWT key Secret, a file per
	// key. Its key is a test key, used nowhere else.
	currentJWTFormat = "testdata/formats/jwt-2.0"
	// goldenPassword is the password of every account of the golden
	// accounts, hashed as internal/accounts/password's golden file.
	goldenPassword = "golden password"
	goldenHash     = "$pbkdf2-sha256$i=600000$AAECAwQFBgcICQoLDA0ODw$B4vNBfTsCZ53XCfNF84dTNg50415w+uvPQ8vbDXr+fA"
)

// goldenAccounts are the accounts of currentAccountsFormat: the admin, and a
// disabled user with both capabilities.
//
//nolint:gosec // the hash of a test password
func goldenAccounts() map[string]*accounts.Account {
	return map[string]*accounts.Account{
		"admin": {
			Enabled:       true,
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin},
			PasswordMtime: "2026-12-01T10:00:00Z",
			PasswordHash:  goldenHash,
		},
		"alice": {
			Capabilities:  []accounts.AccountCapability{accounts.AccountCapabilityLogin, accounts.AccountCapabilityAPIKey},
			PasswordMtime: "2026-12-02T11:30:00+01:00",
			PasswordHash:  goldenHash,
		},
	}
}

// TestAccountsFormatWrite checks that the golden accounts encode to the
// current golden file, byte for byte.
func TestAccountsFormatWrite(t *testing.T) {
	t.Parallel()

	want, err := os.ReadFile(currentAccountsFormat)
	require.NoError(t, err)
	got, err := EncodeAccounts(goldenAccounts())
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

// TestAccountsFormatRead checks that every golden file still reads, and
// that its passwords still verify; the current one reads as the golden
// accounts.
func TestAccountsFormatRead(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("testdata/formats/accounts-*.yaml")
	require.NoError(t, err)
	require.Contains(t, files, filepath.FromSlash(currentAccountsFormat))
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(f) //nolint:gosec // the test's own files
			require.NoError(t, err)
			users, err := DecodeAccounts(b)
			require.NoError(t, err)
			require.Contains(t, users, "admin")
			for name, u := range users {
				ok, _, err := password.Verify(u.PasswordHash, goldenPassword)
				require.NoError(t, err, name)
				assert.True(t, ok, name)
			}
			if f == filepath.FromSlash(currentAccountsFormat) {
				assert.Equal(t, goldenAccounts(), users)
			}
		})
	}
}

// TestJWTFormatWrite checks that the JWT key Secret of the golden key is
// the current golden files, byte for byte. internal/session's
// TestJWTFormatRead checks that the server reads every golden key.
func TestJWTFormatWrite(t *testing.T) {
	t.Parallel()

	private, err := os.ReadFile(filepath.Join(currentJWTFormat, privateKeyFile))
	require.NoError(t, err)
	public, err := os.ReadFile(filepath.Join(currentJWTFormat, publicKeyFile))
	require.NoError(t, err)
	block, _ := pem.Decode(private)
	require.NotNil(t, block)
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	require.NoError(t, err)

	got := jwtSecretData(key)
	assert.Equal(t, map[string]string{privateKeyFile: string(private), publicKeyFile: string(public)},
		map[string]string{privateKeyFile: string(got[privateKeyFile]), publicKeyFile: string(got[publicKeyFile])})
}
