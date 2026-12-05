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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/pkg/rbac"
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
			policy:    "p, alice, instances, read, prod/*/*",
			valid:     true,
			wantLines: []string{"Valid"},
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
			name:   "line that never matches",
			policy: "p, alice, instances, read, prod/*/*\np, alice, instances, read, prod/-*/*",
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

			dropped, err := rbac.ValidatePolicy(t.Context(), nil, path)
			var out bytes.Buffer
			assert.Equal(t, tc.valid, printValidation(&out, dropped, err))
			for _, line := range tc.wantLines {
				assert.Contains(t, out.String(), line)
			}
		})
	}
}
