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

package k8s

import (
	"context"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// A plugin backend calling with a delegated user token must not learn the
// user's groups, which the token carries sealed (spec 013 §4.8).
func TestGetPluginContext_Groups(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc       string
		claims     jwt.MapClaims
		delegation *rbac.Delegation
		wantGroups []string
	}{
		{
			desc:       "session token",
			claims:     jwt.MapClaims{"sub": "alice:login", "groups": []any{"dba"}},
			wantGroups: []string{"dba"},
		},
		{
			desc: "delegated user token",
			claims: jwt.MapClaims{
				"sub":                          "alice:login",
				plugintoken.PrincipalTypeClaim: plugintoken.PrincipalTypeDelegated,
				plugintoken.ActClaim:           map[string]any{"sub": "plugin:main/sql-explorer", plugintoken.PluginUIDClaim: "uid"},
			},
			delegation: &rbac.Delegation{Groups: []string{"dba"}},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			tc.claims["iss"] = session.SessionManagerClaimsIssuer
			kind := session.KindSession
			if tc.delegation != nil {
				kind = session.KindDelegated
			}
			token := &jwt.Token{Header: map[string]any{"typ": string(kind)}, Claims: tc.claims}
			ctx := context.WithValue(context.Background(), common.UserCtxKey, token) //nolint:staticcheck // the JWT middleware stores the token under this key
			if tc.delegation != nil {
				ctx = rbac.WithDelegation(ctx, *tc.delegation)
			}
			h := &k8sHandler{
				kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "openeverest-system").WithKubernetesClient(
					fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).Build(),
				),
			}

			pc, err := h.GetPluginContext(ctx, "main")
			require.NoError(t, err)

			assert.Equal(t, "alice", pc.User)
			assert.Equal(t, tc.wantGroups, pc.Groups)
		})
	}
}
