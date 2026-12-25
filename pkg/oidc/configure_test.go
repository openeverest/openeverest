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

package oidc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseScopes(t *testing.T) {
	t.Parallel()

	tcases := []struct {
		name   string
		input  string
		output []string
	}{
		{name: "empty string", input: "", output: []string{}},
		{name: "only separators and spaces", input: " , ,, ", output: []string{}},
		{name: "no spaces", input: "openid,profile,email", output: []string{"openid", "profile", "email"}},
		{name: "space after comma", input: "openid, profile, email", output: []string{"openid", "profile", "email"}},
		{name: "openid not first", input: "email, openid", output: []string{"email", "openid"}},
		{name: "surrounding whitespace", input: "  openid ,\temail\n", output: []string{"openid", "email"}},
		{name: "empty entries", input: "openid,,email,", output: []string{"openid", "email"}},
		{name: "duplicates keep first occurrence", input: "openid, email, openid,email", output: []string{"openid", "email"}},
	}
	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.output, ParseScopes(tc.input))
		})
	}
}

func TestValidateParsedScopes(t *testing.T) {
	t.Parallel()

	tcases := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "openid only", input: "openid"},
		{name: "openid after a space", input: "email, openid"},
		{name: "openid surrounded by spaces", input: "profile,  openid  ,email"},
		{name: "missing openid", input: "profile, email", wantErr: true},
		{name: "openid as a substring is not enough", input: "openid-connect, email", wantErr: true},
		{name: "empty", input: " , ", wantErr: true},
	}
	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateScopes(ParseScopes(tc.input))
			if tc.wantErr {
				assert.EqualError(t, err, "scopes must contain 'openid'")
				return
			}
			assert.NoError(t, err)
		})
	}
}
