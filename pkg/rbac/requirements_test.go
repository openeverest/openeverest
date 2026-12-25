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
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tierSegments returns the number of segments of resource's RBAC objects.
func tierSegments(t *testing.T, resource string) int {
	t.Helper()
	switch {
	case IsGlobalResource(resource):
		return 1
	case IsClusterScopedResource(resource):
		return 2 //nolint:mnd
	case IsClusterNamespacedResource(resource):
		return 3 //nolint:mnd
	}
	t.Errorf("resource %q has no scope tier", resource)
	return 0
}

// TestRequirementsTableIsWellFormed checks every grant of the table names
// a resource, an action, and an object of the resource's scope tier.
func TestRequirementsTableIsWellFormed(t *testing.T) {
	t.Parallel()

	checkGrant := func(t *testing.T, where, resource, action string, object ObjectTemplate) {
		t.Helper()
		assert.Contains(t, AllResources, resource, "%s: unknown resource", where)
		assert.Contains(t, SupportedActions, action, "%s: unknown action", where)
		assert.NotEqual(t, ActionAll, action, "%s: a requirement names one action", where)
		assert.Len(t, object, tierSegments(t, resource), "%s: object %s is not of %s's scope tier", where, object, resource)
	}
	checkRequirements := func(t *testing.T, where string, rs []Requirement) {
		t.Helper()
		for i, r := range rs {
			checkGrant(t, fmt.Sprintf("%s requirement %d", where, i), r.Resource, r.Action, r.Object)
		}
	}

	all := slices.Concat(Operations, PseudoOperations, Routes)
	for _, op := range all {
		t.Run(op.ID, func(t *testing.T) {
			t.Parallel()
			if op.Access != AccessGranted {
				assert.Empty(t, op.Object)
				assert.Empty(t, op.Requires)
				assert.Nil(t, op.Alternative)
				return
			}
			if op.ObjectResolver == "" {
				checkGrant(t, "own grant", op.Resource, op.Action, op.Object)
			}
			checkRequirements(t, "", op.Requires)
			for i, c := range op.Conditional {
				checkGrant(t, fmt.Sprintf("condition %d", i), c.Resource, c.Action, c.Object)
				assert.NotEmpty(t, c.EnforcedBy)
			}
			if a := op.Alternative; a != nil {
				assert.Contains(t, SupportedActions, a.Action)
				checkRequirements(t, "alternative", a.Requires)
			}
			if l := op.List; l != nil {
				checkRequirements(t, "list", l.Requires)
			}
		})
	}
}

// TestAuthzHooksAreNamed checks AuthzHooks lists every hook the table
// names, so whoever implements them can check none is missing.
func TestAuthzHooksAreNamed(t *testing.T) {
	t.Parallel()

	for _, op := range slices.Concat(Operations, PseudoOperations, Routes) {
		named := slices.Clone(op.Hooks)
		named = append(named, op.ObjectResolver, op.PublicWhen)
		for _, r := range op.Requires {
			named = append(named, r.EnforcedBy)
		}
		for _, c := range op.Conditional {
			named = append(named, c.When, c.EnforcedBy)
		}
		if a := op.Alternative; a != nil {
			named = append(named, a.Hooks...)
		}
		if l := op.List; l != nil {
			named = append(named, l.Hooks...)
		}
		for _, hook := range named {
			if hook != "" {
				assert.Contains(t, AuthzHooks, hook, "%s names a hook AuthzHooks lacks", op.ID)
			}
		}
	}
}

func TestLookupOperation(t *testing.T) {
	t.Parallel()

	op, ok := LookupOperation("getInstanceConnection")
	require.True(t, ok)
	assert.Equal(t, ResourceInstances, op.Resource)
	assert.Equal(t, ActionReadConnection, op.Action)

	op, ok = LookupOperation("useSecret")
	require.True(t, ok)
	assert.Equal(t, KindPseudoOperation, op.Kind)

	_, ok = LookupOperation("pluginProxy")
	assert.False(t, ok, "a route is not an operation a review may ask about")
	_, ok = LookupOperation("noSuchOperation")
	assert.False(t, ok)
}

func TestObjectTemplateRender(t *testing.T) {
	t.Parallel()

	op, ok := LookupOperation("createBackup")
	require.True(t, ok)

	testCases := []struct {
		name         string
		params       map[string]string
		wantObject   string
		wantSegments []string
		wantBound    bool
	}{
		{
			name:         "instance backup",
			params:       map[string]string{"cluster": "main", "namespace": "dev", "instance": "db"},
			wantObject:   "main/dev/db",
			wantSegments: []string{"main", "dev", "db"},
			wantBound:    true,
		},
		{
			name:         "External backup is keyed namespace-wide",
			params:       map[string]string{"cluster": "main", "namespace": "dev"},
			wantObject:   "main/dev/*",
			wantSegments: []string{"main", "dev", "*"},
			wantBound:    true,
		},
		{
			name:         "unbound namespace",
			params:       map[string]string{"cluster": "main"},
			wantObject:   "main//*",
			wantSegments: []string{"main", Unbound, "*"},
			wantBound:    false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			object, bound := op.Object.Render(tc.params, op.Absent())
			assert.Equal(t, tc.wantObject, object)
			assert.Equal(t, tc.wantBound, bound)
			segments, _ := op.Object.Segments(tc.params, op.Absent())
			assert.Equal(t, tc.wantSegments, segments)
		})
	}
	assert.Equal(t, "{cluster}/{namespace}/{instance}", op.Object.String())

	// Without absent values, an unset owner is unbound, as in a review.
	segments, bound := op.Object.Segments(map[string]string{"cluster": "main", "namespace": "dev"}, nil)
	assert.Equal(t, []string{"main", "dev", Unbound}, segments)
	assert.False(t, bound)
}

func TestWhenHolds(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		when   When
		params map[string]string
		want   bool
	}{
		{name: "zero always holds", when: When{}, params: nil, want: true},
		{name: "set", when: When{Set: []string{"a"}}, params: map[string]string{"a": "x"}, want: true},
		{name: "set but empty", when: When{Set: []string{"a"}}, params: map[string]string{"a": ""}, want: false},
		{name: "unset", when: When{Unset: []string{"a"}}, params: map[string]string{"b": "x"}, want: true},
		{name: "unset but set", when: When{Unset: []string{"a"}}, params: map[string]string{"a": "x"}, want: false},
		{name: "any set", when: When{AnySet: []string{"a", "b"}}, params: map[string]string{"b": "x"}, want: true},
		{name: "none of any set", when: When{AnySet: []string{"a", "b"}}, params: nil, want: false},
		{name: "differ", when: When{Differ: []string{"a", "b"}}, params: map[string]string{"a": "x", "b": "y"}, want: true},
		{name: "same", when: When{Differ: []string{"a", "b"}}, params: map[string]string{"a": "x", "b": "x"}, want: false},
		{name: "differ with one unset", when: When{Differ: []string{"a", "b"}}, params: map[string]string{"a": "x"}, want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.when.Holds(tc.params))
		})
	}
}

func TestParamField(t *testing.T) {
	t.Parallel()

	op, ok := LookupOperation("createInstance")
	require.True(t, ok)
	p, ok := op.Param("instancePreset")
	require.True(t, ok)
	assert.Equal(t, "metadata.annotations[openeverest.io/instance-preset]", p.Field())
	assert.Equal(t, FromBody, p.In)

	op, ok = LookupOperation("deleteBackup")
	require.True(t, ok)
	p, ok = op.Param("instance")
	require.True(t, ok)
	assert.Equal(t, "spec.origin.instanceRef.name", p.Field())
	assert.Equal(t, FromStored, p.In)
	assert.True(t, op.FetchesStored())

	op, ok = LookupOperation("getInstance")
	require.True(t, ok)
	assert.False(t, op.FetchesStored())
}
