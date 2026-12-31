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
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// countingHasher counts the verifications it runs. Its hash of a password
// is "$fake$<password>", so the tests need no PBKDF2.
type countingHasher struct {
	verifications atomic.Int32
}

func (h *countingHasher) Hash(_ context.Context, pw string) (string, error) {
	return "$fake$" + pw, nil
}

func (h *countingHasher) Verify(_ context.Context, encoded, pw string) (bool, bool, error) {
	h.verifications.Add(1)
	return strings.TrimPrefix(encoded, "$fake$") == pw && strings.HasPrefix(encoded, "$fake$"), false, nil
}

func TestAuthenticateVerifiesOnce(t *testing.T) {
	t.Parallel()
	const usersFile = `alice:
  enabled: true
  capabilities: [login]
  passwordHash: $fake$alicepw
bob:
  enabled: false
  capabilities: [login]
  passwordHash: $fake$bobpw
carol:
  enabled: true
  capabilities: [apiKey]
  passwordHash: $fake$carolpw
dave:
  enabled: true
  capabilities: [login]
  passwordHash: davepw
`
	tests := []struct {
		name     string
		user     string
		password string
		wantErr  error
	}{
		{name: "an unknown user", user: "mallory", password: "alicepw", wantErr: accounts.ErrAccountNotFound},
		{name: "a wrong password", user: "alice", password: "bobpw", wantErr: accounts.ErrIncorrectPassword},
		{name: "a correct password", user: "alice", password: "alicepw"},
		{name: "a disabled user with a wrong password", user: "bob", password: "alicepw", wantErr: accounts.ErrIncorrectPassword},
		{name: "a disabled user", user: "bob", password: "bobpw", wantErr: accounts.ErrAccountDisabled},
		{name: "a user without the login capability", user: "carol", password: "carolpw", wantErr: accounts.ErrInsufficientCapabilities},
		{name: "a password stored in plain text", user: "dave", password: "davepw"},
		{name: "a wrong password stored in plain text", user: "dave", password: "alicepw", wantErr: accounts.ErrIncorrectPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			secret := userSecret(usersFile)
			secret.Annotations = map[string]string{"insecure-password/dave": "true"}
			c := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(secret).Build()
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(c)
			hasher := &countingHasher{}
			mgr := &Manager{accountManager: k.AccountsWithHasher(hasher), l: zap.NewNop().Sugar()}

			err := mgr.Authenticate(context.Background(), tt.user, tt.password)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, int32(1), hasher.verifications.Load(), "one verification per attempt")
		})
	}
}
