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

package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/api/v2/contract"
)

func TestPrivateKey(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		provider string
		name     string
		want     string
	}{
		{provider: "percona-postgresql", name: "role-job", want: "percona-postgresql.providers.openeverest.io/role-job"},
		{provider: "altinity-clickhouse", name: "cluster", want: "altinity-clickhouse.providers.openeverest.io/cluster"},
	}
	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()
			key := PrivateKey(tc.provider, tc.name)
			assert.Equal(t, tc.want, key)
			assert.False(t, contract.IsCoreKey(key), "a private key is never in a core domain")
		})
	}
}
