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

package contract_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// The variables are a contract with every client and extension, and none of
// them may fall in a prefix Kubernetes' service links use.
func TestEnvNames(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		contract.URLEnv:         "OPENEVEREST_URL",
		contract.TokenEnv:       "OPENEVEREST_TOKEN",
		contract.TokenFileEnv:   "OPENEVEREST_TOKEN_FILE",
		contract.UsernameEnv:    "OPENEVEREST_USERNAME",
		contract.PasswordEnv:    "OPENEVEREST_PASSWORD",
		contract.NamespaceEnv:   "OPENEVEREST_NAMESPACE",
		contract.ClusterNameEnv: "OPENEVEREST_CLUSTER_NAME",
		contract.ContextEnv:     "OPENEVEREST_CONTEXT",
		contract.ConfigEnv:      "OPENEVEREST_CONFIG",
		contract.CAFileEnv:      "OPENEVEREST_CA_FILE",
	} {
		assert.Equal(t, want, name)
		assert.True(t, strings.HasPrefix(name, "OPENEVEREST_"), name)
		assert.False(t, contract.IsReservedEnv(name), name)
	}
}

func TestIsReservedEnv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{name: "OPENEVEREST_SERVER_SERVICE_HOST", want: true},
		{name: "OPENEVEREST_SERVER_PORT", want: true},
		{name: "OPENEVEREST_CONTROLLER_SERVICE_PORT", want: true},
		{name: "OPENEVEREST_SERVER", want: false},
		{name: "OPENEVEREST_URL", want: false},
		{name: "OPENEVEREST_SERVERLESS", want: false},
		{name: "EVEREST_SERVER_SERVICE_HOST", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, contract.IsReservedEnv(tc.name))
		})
	}
}
