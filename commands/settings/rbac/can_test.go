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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteCan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		can, pretty, asYAML bool
		want                string
	}{
		{"allow", true, true, false, "Yes\n"},
		{"deny", false, true, false, "No\n"},
		{"json allow", true, false, false, "{\"can\":true}\n"},
		{"json deny", false, false, false, "{\"can\":false}\n"},
		{"yaml", false, false, true, "can: false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			require.NoError(t, writeCan(&out, tc.can, tc.pretty, tc.asYAML))
			assert.Equal(t, tc.want, out.String())
		})
	}
}
