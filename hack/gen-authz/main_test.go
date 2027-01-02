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

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repoRoot = "../.."

// TestGeneratedFilesAreCurrent checks the committed outputs are what the
// committed spec generates.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := func(name string) string { return filepath.Join(dir, name) }
	require.NoError(t, run(repoRoot, filepath.Join(repoRoot, "api/openapi/http-api.yaml"), outputs{
		requirements: out("requirements.gen.go"),
		resources:    out("resources.gen.go"),
		ts:           out("authz.gen.ts"),
		gates:        out("gates.gen.go"),
	}))

	for generated, committed := range map[string]string{
		"requirements.gen.go": "internal/rbac/requirements.gen.go",
		"resources.gen.go":    "internal/rbac/resources.gen.go",
		"authz.gen.ts":        "ui/api/authz.gen.ts",
		"gates.gen.go":        "internal/server/handlers/rbac/gates.gen.go",
	} {
		want, err := os.ReadFile(filepath.Join(repoRoot, committed)) //nolint:gosec // the committed files the test names
		require.NoError(t, err)
		got, err := os.ReadFile(out(generated))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s is stale: run make generate", committed)
	}
}

// specWith returns a minimal document with one path holding operations,
// given as YAML.
func specWith(t *testing.T, pathItem string) *openapi3.T {
	t.Helper()
	doc := `openapi: 3.0.2
info: {title: t, version: "1"}
security:
  - BearerAuth: []
x-openeverest-authz-pseudo-operations: {}
x-openeverest-authz-routes: []
paths:
  /clusters/{cluster}/namespaces/{namespace}/things:
    x-openeverest-resource-name: instances
` + pathItem + `
components:
  securitySchemes:
    BearerAuth: {type: http, scheme: bearer}
`
	loaded, err := openapi3.NewLoader().LoadFromData([]byte(doc))
	require.NoError(t, err)
	return loaded
}

func TestBuildRefuses(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		pathItem string
		wantErr  string
	}{
		{
			name: "operation without x-openeverest-authz",
			pathItem: `    get:
      operationId: listThings
      responses: {"200": {description: ok}}`,
			wantErr: "no x-openeverest-authz",
		},
		{
			name: "public operation that requires authentication",
			pathItem: `    get:
      operationId: listThings
      x-openeverest-authz: {public: true}
      responses: {"200": {description: ok}}`,
			wantErr: "public is true",
		},
		{
			name: "unknown param in the object",
			pathItem: `    get:
      operationId: getThing
      x-openeverest-authz: {object: '{cluster}/{namespace}/{thing}'}
      responses: {"200": {description: ok}}`,
			wantErr: "unknown param thing",
		},
		{
			name: "create without name",
			pathItem: `    post:
      operationId: createThing
      x-openeverest-authz: {object: '{cluster}/{namespace}/*'}
      responses: {"200": {description: ok}}`,
			wantErr: "must declare name",
		},
		{
			name: "delegated set to its default",
			pathItem: `    get:
      operationId: getThing
      x-openeverest-authz: {authenticated: true, delegated: true}
      responses: {"200": {description: ok}}`,
			wantErr: "delegated: true is the default",
		},
		{
			name: "public operation refusing delegated tokens",
			pathItem: `    get:
      operationId: getThing
      security: []
      x-openeverest-authz: {public: true, delegated: false}
      responses: {"200": {description: ok}}`,
			wantErr: "a public operation takes no token",
		},
		{
			name: "unknown action",
			pathItem: `    get:
      operationId: getThing
      x-openeverest-authz: {action: peek, object: '{cluster}/{namespace}/*'}
      responses: {"200": {description: ok}}`,
			wantErr: `unknown action "peek"`,
		},
		{
			name: "unknown field",
			pathItem: `    get:
      operationId: getThing
      x-openeverest-authz: {objekt: '{cluster}/{namespace}/*'}
      responses: {"200": {description: ok}}`,
			wantErr: `unknown field "objekt"`,
		},
		{
			name: "body param without its field",
			pathItem: `    post:
      operationId: createThing
      x-openeverest-authz:
        object: '{cluster}/{namespace}/{name}'
        params: {name: null}
      responses: {"200": {description: ok}}`,
			wantErr: "param name: no from",
		},
		{
			name: "list that needs no grant and no unknown-cluster grants",
			pathItem: `    get:
      operationId: listThings
      x-openeverest-authz:
        authenticated: true
        list: {hooks: [thingReadable]}
      responses: {"200": {description: ok}}`,
			wantErr: "must say which grants show an unknown cluster",
		},
		{
			name: "requirement on an undeclared resource",
			pathItem: `    get:
      operationId: getThing
      x-openeverest-authz:
        object: '{cluster}/{namespace}/*'
        requires: [{grant: 'gadgets:read:{cluster}/{namespace}/*'}]
      responses: {"200": {description: ok}}`,
			wantErr: `resource "gadgets" is not the x-openeverest-resource-name of any path`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := build(specWith(t, tc.pathItem))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestBuildDefaults(t *testing.T) {
	t.Parallel()

	built, err := build(specWith(t, `    get:
      operationId: getThing
      x-openeverest-authz:
        object: '{cluster}/{namespace}/{instance}'
        params:
          instance: {from: spec.instanceRef.name, absent: '*'}
          preset: metadata.annotations[openeverest.io/instance-preset]
      responses: {"200": {description: ok}}
    post:
      operationId: createThing
      x-openeverest-authz:
        object: '{cluster}/{namespace}/{name}'
        params: {name: metadata.name}
      responses: {"200": {description: ok}}`))
	require.NoError(t, err)
	require.Len(t, built.Operations, 2)

	create, get := built.Operations[0], built.Operations[1]
	assert.Equal(t, "createThing", create.ID)
	assert.Equal(t, "create", create.Action, "POST defaults to create")
	assert.Equal(t, "instances", create.Resource, "the resource defaults to the path's")
	wantCreate := []param{
		{Name: "cluster", In: fromPath},
		{Name: "namespace", In: fromPath, From: []string{"metadata", "namespace"}},
		{Name: "name", In: fromBody, From: []string{"metadata", "name"}},
	}
	assert.Equal(t, wantCreate, create.Params)

	assert.Equal(t, "read", get.Action, "GET defaults to read")
	wantGet := []param{
		{Name: "cluster", In: fromPath},
		{Name: "namespace", In: fromPath, From: []string{"metadata", "namespace"}},
		{Name: "instance", In: fromStored, From: []string{"spec", "instanceRef", "name"}, Absent: "*"},
		{Name: "preset", In: fromStored, From: []string{"metadata", "annotations", "openeverest.io/instance-preset"}},
	}
	assert.Equal(t, wantGet, get.Params)
	assert.False(t, get.RefusesDelegated, "a delegated token is allowed by default")
}

func TestBuildRefusesDelegated(t *testing.T) {
	t.Parallel()

	built, err := build(specWith(t, `    get:
      operationId: getThing
      x-openeverest-authz: {authenticated: true, delegated: false}
      responses: {"200": {description: ok}}`))
	require.NoError(t, err)
	require.Len(t, built.Operations, 1)
	assert.True(t, built.Operations[0].RefusesDelegated)
	assert.Contains(t, string(emitRequirementsOrFail(t, built)), "RefusesDelegated: true,")
}

func emitRequirementsOrFail(t *testing.T, built *table) []byte {
	t.Helper()
	out, err := emitRequirements(built)
	require.NoError(t, err)
	return out
}

func TestParsePath(t *testing.T) {
	t.Parallel()

	testCases := map[string][]string{
		".":                    {},
		"spec.storageRef.name": {"spec", "storageRef", "name"},
		"metadata.annotations[openeverest.io/instance-preset]": {"metadata", "annotations", "openeverest.io/instance-preset"},
		"a[b.c].d": {"a", "b.c", "d"},
	}
	for path, want := range testCases {
		got, err := parsePath(path)
		require.NoError(t, err, path)
		assert.Equal(t, want, got, path)
	}
	for _, bad := range []string{"", "a..b", "a[b"} {
		_, err := parsePath(bad)
		assert.Error(t, err, bad)
	}
}

func TestEmitTypeScriptNamesEveryReviewableOperation(t *testing.T) {
	t.Parallel()

	built, err := load(filepath.Join(repoRoot, "api/openapi/http-api.yaml"))
	require.NoError(t, err)
	ts := string(emitTypeScript(built))
	for _, op := range append(append([]operation{}, built.Operations...), built.PseudoOperations...) {
		assert.Contains(t, ts, "  | '"+op.ID+"'", op.ID)
	}
	for _, route := range built.Routes {
		assert.NotContains(t, ts, "'"+route.ID+"'", "a route is not reviewable")
	}
	assert.True(t, strings.HasPrefix(ts, "// Code generated by gen-authz"))
}
