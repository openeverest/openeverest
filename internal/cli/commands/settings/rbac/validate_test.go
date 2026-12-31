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

package rbac

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrintValidation(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		name      string
		policy    string
		valid     bool
		wantLines []string
	}{
		{
			name:      "valid",
			policy:    "p, alice, namespaces, read, prod/*\np, alice, instances, read, prod/*/*",
			valid:     true,
			wantLines: []string{"Valid"},
		},
		{
			name:   "a namespace the subject may not read",
			policy: "p, alice, instances, read, prod/dev/*",
			valid:  true,
			wantLines: []string{
				"Line 'p, alice, instances, read, prod/dev/*': alice may not read namespace prod/dev (namespaces:read), so the UI does not show it to them",
				"Valid",
			},
		},
		{
			name:   "invalid form",
			policy: "p, alice, instances, read, **",
			valid:  false,
			wantLines: []string{
				"Invalid",
				"invalid policy term '**': '**' is not supported",
			},
		},
		{
			name:   "wrong arity",
			policy: "p, alice, instances, read, prod/*",
			valid:  false,
			wantLines: []string{
				"Invalid",
				"object 'prod/*' has 2 segments, but 'instances' objects have 3",
			},
		},
		{
			name:   "a policy of OpenEverest 1.x",
			policy: "p, role:dba, namespaces, read, *\np, role:dba, database-clusters, *, */*\ng, alice, role:dba",
			valid:  false,
			wantLines: []string{
				"Invalid",
				"this is a policy of OpenEverest 1.x",
				"openeverest-v1-to-v2 converts it",
			},
		},
		{
			name:   "a policy naming resources of both versions",
			policy: "p, alice, database-clusters, read, */*\np, alice, instances, read, */*/*",
			valid:  false,
			wantLines: []string{
				"Invalid",
				"unknown resource name 'database-clusters'",
			},
		},
		{
			name:   "line that never matches",
			policy: "p, alice, namespaces, read, prod/*\np, alice, instances, read, prod/*/*\np, alice, instances, read, prod/-*/*",
			valid:  true,
			wantLines: []string{
				"Line 'p, alice, instances, read, prod/-*/*': no DNS-1123 name matches '-*'",
				"Everest ignores it",
				"Valid",
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "policy.csv")
			require.NoError(t, os.WriteFile(path, []byte(tc.policy), 0o600))

			validation, err := validatePolicy(t.Context(), nil, path)
			var out bytes.Buffer
			require.NoError(t, writeValidation(&out, validation, err, false))
			var result validationResult
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			assert.Equal(t, tc.valid, result.Valid)
			if err != nil {
				assert.Equal(t, err.Error(), result.Error)
			}
			require.Len(t, result.Dropped, len(validation.Dropped))
			for i, rule := range validation.Dropped {
				assert.Equal(t, rule.String(), result.Dropped[i])
			}
			require.Len(t, result.Warnings, len(validation.Warnings))
			for i, warning := range validation.Warnings {
				assert.Equal(t, warning.String(), result.Warnings[i])
			}
			var yamlOut bytes.Buffer
			require.NoError(t, writeValidation(&yamlOut, validation, err, true))
			assert.YAMLEq(t, out.String(), yamlOut.String())
			out.Reset()
			assert.Equal(t, tc.valid, printValidation(&out, validation, err))
			for _, line := range tc.wantLines {
				assert.Contains(t, out.String(), line)
			}
		})
	}
}

// TestValidatePolicy_V1Docs validates the examples of v1's RBAC
// documentation, which the migration's tests convert.
func TestValidatePolicy_V1Docs(t *testing.T) {
	t.Parallel()

	_, err := validatePolicy(t.Context(), nil, "../../../../v1tov2/convert/platform/testdata/v1-policy-docs.csv")
	require.ErrorIs(t, err, errV1Policy)
}
