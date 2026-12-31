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
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/rbac"
)

// TestCanExamples checks that every example of `settings rbac can` names a
// v2 RBAC resource, a valid action and an object with as many segments as
// the resource's objects have, so that copying one gives a right answer
// (#3712).
func TestCanExamples(t *testing.T) {
	t.Parallel()

	const prefix = "openeverest settings rbac can "
	var examples int
	for line := range strings.SplitSeq(canCmdExamples, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		examples++
		args := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(line, prefix), "'", ""))
		require.Len(t, args, 4, "%q: subject, action, resource and object", line)
		action, resource, object := args[1], args[2], args[3]

		assert.True(t, rbac.ValidateAction(action), "%q: unknown action %q", line, action)
		assert.True(t, slices.Contains(rbac.AllResources, resource), "%q: %q is not a v2 RBAC resource", line, resource)
		if object == "*" || object == "all" {
			continue
		}
		want := 0
		switch {
		case rbac.IsGlobalResource(resource):
			want = 1
		case rbac.IsClusterScopedResource(resource):
			want = 2
		case rbac.IsClusterNamespacedResource(resource):
			want = 3
		}
		assert.Len(t, strings.Split(object, "/"), want, "%q: the objects of %s have %d segments", line, resource, want)
	}
	assert.Positive(t, examples, "no example found")
}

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
