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
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// selectorTypes are the types TestSelector reads params from.
const selectorTypes = `package p

type Meta struct {
	Name        string            ` + "`json:\"name\"`" + `
	Namespace   string            ` + "`json:\"namespace\"`" + `
	Annotations map[string]string ` + "`json:\"annotations\"`" + `
}

type Ref struct {
	Name string ` + "`json:\"name\"`" + `
}

type Common struct {
	Class Ref ` + "`json:\"classRef\"`" + `
}

type ObjectSpec struct {
	Common ` + "`json:\",inline\"`" + `

	Owner   *Ref   ` + "`json:\"ownerRef,omitempty\"`" + `
	Storage Ref    ` + "`json:\"storageRef\"`" + `
	Count   int    ` + "`json:\"count\"`" + `
	Plain   string
}

type Object struct {
	Meta ` + "`json:\"metadata\"`" + `

	Spec ObjectSpec ` + "`json:\"spec\"`" + `
}

type Shadowing struct {
	Meta ` + "`json:\"metadata\"`" + `

	Name string ` + "`json:\"title\"`" + `
}
`

func TestSelector(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "p.go", selectorTypes, 0)
	require.NoError(t, err)
	pkg, err := (&types.Config{Importer: importer.Default()}).Check("p", fset, []*ast.File{file}, nil)
	require.NoError(t, err)
	pointerTo := func(name string) types.Type {
		return types.NewPointer(pkg.Scope().Lookup(name).Type())
	}

	testCases := []struct {
		name       string
		typ        string
		path       []string
		wantExpr   string
		wantGuards []string
		wantErr    string
	}{
		{name: "embedded metadata is promoted", typ: "Object", path: []string{"metadata", "name"}, wantExpr: "o.Name"},
		{name: "a field through a value", typ: "Object", path: []string{"spec", "storageRef", "name"}, wantExpr: "o.Spec.Storage.Name"},
		{name: "a field through a pointer is guarded", typ: "Object", path: []string{"spec", "ownerRef", "name"}, wantExpr: "o.Spec.Owner.Name", wantGuards: []string{"o.Spec.Owner != nil"}},
		{name: "an inline struct's field is promoted", typ: "Object", path: []string{"spec", "classRef", "name"}, wantExpr: "o.Spec.Class.Name"},
		{name: "a map entry", typ: "Object", path: []string{"metadata", "annotations", "example.com/key"}, wantExpr: `o.Annotations["example.com/key"]`},
		{name: "an untagged field by its Go name", typ: "Object", path: []string{"spec", "Plain"}, wantExpr: "o.Spec.Plain"},
		{name: "a shadowed field is not promoted", typ: "Shadowing", path: []string{"metadata", "name"}, wantExpr: "o.Meta.Name"},
		{name: "the shadowing field", typ: "Shadowing", path: []string{"title"}, wantExpr: "o.Name"},
		{name: "unknown field", typ: "Object", path: []string{"spec", "nope"}, wantErr: "has no field nope"},
		{name: "not a string", typ: "Object", path: []string{"spec", "count"}, wantErr: "not a string"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			expr, guards, err := selector("o", pointerTo(tc.typ), tc.path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantExpr, expr)
			assert.Equal(t, tc.wantGuards, guards)
		})
	}
}

func TestEmitGatesRefuses(t *testing.T) {
	t.Parallel()

	tbl, err := load(filepath.Join(repoRoot, "api/openapi/http-api.yaml"))
	require.NoError(t, err)
	handler, err := loadHandler(repoRoot)
	require.NoError(t, err)

	without := func(id string) map[string]string {
		m := maps.Clone(handWritten)
		delete(m, id)
		return m
	}
	with := func(id string) map[string]string {
		m := maps.Clone(handWritten)
		m[id] = "a reason"
		return m
	}
	testCases := []struct {
		name        string
		handWritten map[string]string
		wantErr     string
	}{
		{name: "list hooks", handWritten: without("listEvents"), wantErr: "listEvents: list hooks need a hand-written method"},
		{name: "a hand-written operation that does not exist", handWritten: with("frobnicate"), wantErr: "hand-written frobnicate is not an operation"},
		{name: "a hand-written operation without a method", handWritten: with("versionInfo"), wantErr: "hand-written versionInfo has no method"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := emitGates(tbl, handler, tc.handWritten)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
	t.Run("an operation refusing delegated tokens", func(t *testing.T) {
		t.Parallel()

		refusing := *tbl
		refusing.Operations = slices.Clone(tbl.Operations)
		for i := range refusing.Operations {
			if refusing.Operations[i].ID == "getSettings" {
				refusing.Operations[i].RefusesDelegated = true
			}
		}
		_, err := emitGates(&refusing, handler, handWritten)
		require.ErrorContains(t, err, "getSettings: refusing delegated tokens needs a hand-written method")
	})
}
