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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// The header names are a wire contract with the UI, the generated clients
// and every plugin backend.
func TestHeaderNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "OpenEverest-Delegated-Token", contract.DelegatedTokenHeader)
	assert.Equal(t, "OpenEverest-Authz-Revision", contract.AuthzRevisionHeader)
	assert.Equal(t, "OpenEverest-Client-Precheck", contract.ClientPrecheckHeader)
}

func TestIsReservedHeader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{name: contract.DelegatedTokenHeader, want: true},
		{name: contract.AuthzRevisionHeader, want: true},
		{name: contract.ClientPrecheckHeader, want: true},
		{name: "openeverest-delegated-token", want: true},
		{name: "OPENEVEREST-ANYTHING", want: true},
		{name: "X-OpenEverest-Anything", want: true},
		{name: "X-Everest-User", want: true},
		{name: "x-everest-user", want: true},
		{name: "Everest-Authz-Revision", want: true},
		{name: "Everest-Anything", want: true},
		{name: "Authorization", want: false},
		{name: "X-Forwarded-For", want: false},
		{name: "Everestish", want: false},
		{name: "OpenEverest", want: false},
		{name: "X-Plugin-OpenEverest-Token", want: false},
		{name: "", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, contract.IsReservedHeader(tc.name))
		})
	}
}
