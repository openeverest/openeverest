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

// Command kubebuilder-fixups rewrites what `kubebuilder create api` and
// `create webhook` get wrong about this repository's layout in the Go files
// they write or edit. It is the Go half of `make generate-kubebuilder-fixups`,
// which kubebuilder runs as the first step of `make generate`.
//
// Kubebuilder imports an API package as <repo>/api/<group>/<version>, built
// from PROJECT's repo, the core module. The types live in their own module,
// github.com/openeverest/openeverest/api/v2, so the import must be rewritten.
// The controller's main.go already imports the existing groups under its own
// names, so after the rewrite a new kind in an existing group would import
// its package twice and add it to the scheme twice: the second import and
// AddToScheme call are dropped. Kubebuilder's envtest suites also load CRDs
// from config/crd/bases, and they live in api/crds.
//
// In the api module, which must not import controller-runtime, a new
// group-version's groupversion_info.go registers its kinds with apimachinery,
// and each *_types.go appends its kinds to objectTypes, as the existing ones
// do, instead of using controller-runtime's scheme.Builder.
//
// Usage: go run ./hack/kubebuilder-fixups <dir>...
//
// It walks each directory and rewrites, in place, only the Go files that hold
// one of those paths, so it is a no-op on a tree kubebuilder hasn't touched.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// scaffoldedAPIPath is the import path kubebuilder builds, quoted so only
	// string literals match, and apiModulePath is where those packages are.
	scaffoldedAPIPath = `"github.com/openeverest/openeverest/v2/api/`
	apiModulePath     = `"github.com/openeverest/openeverest/api/v2/`

	// In the api module: kubebuilder's scheme package and how its *_types.go
	// files register their kinds with it.
	crScheme      = `"sigs.k8s.io/controller-runtime/pkg/scheme"`
	crRegister    = `SchemeBuilder.Register(`
	appendObjects = `objectTypes = append(objectTypes, `
)

var (
	// crdBases matches the CRD directory of kubebuilder's envtest suites,
	// filepath.Join("..", "..", "config", "crd", "bases").
	crdBases = regexp.MustCompile(`"config",\s*"crd",\s*"bases"`)

	groupVersion = regexp.MustCompile(`GroupVersion = schema\.GroupVersion\{Group: "[^"]+", Version: "[^"]+"\}`)
)

// groupVersionInfo is the part of an api module groupversion_info.go after
// its package clause, as in api/core/v1. %s is the GroupVersion assignment.
const groupVersionInfo = `import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is group version used to register these objects.
	%s //nolint:gochecknoglobals // the registration API of every Kubernetes API package

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes) //nolint:gochecknoglobals // the registration API of every Kubernetes API package

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// objectTypes lists the kinds of this group-version. Each *_types.go file
// appends its kinds in init.
var objectTypes []runtime.Object //nolint:gochecknoglobals // filled in init by the *_types.go files

func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, objectTypes...)
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: kubebuilder-fixups <dir>...")
		os.Exit(2)
	}
	for _, dir := range os.Args[1:] {
		if err := filepath.WalkDir(dir, fixDir); err != nil { //nolint:gosec // a directory of this repository, from the Makefile
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func fixDir(p string, d fs.DirEntry, err error) error {
	if err != nil {
		return err
	}
	name := d.Name()
	if d.IsDir() {
		if p != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "node_modules") {
			return filepath.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(name, ".go") {
		return nil
	}
	src, err := os.ReadFile(p) //nolint:gosec // a file of this repository
	if err != nil {
		return err
	}
	out, err := Fix(filepath.ToSlash(p), src)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	if bytes.Equal(src, out) {
		return nil
	}
	fmt.Fprintf(os.Stdout, "kubebuilder-fixups: rewrote %s\n", p)
	info, err := d.Info()
	if err != nil {
		return err
	}
	return os.WriteFile(p, out, info.Mode().Perm()) //nolint:gosec // a file of this repository, which the walk just read
}

// Fix returns the file at path, holding src, with what kubebuilder gets wrong
// rewritten, or src itself when it holds none of it. path is relative to the
// root of the repository, with slashes.
func Fix(path string, src []byte) ([]byte, error) {
	inAPI := strings.HasPrefix(path, "api/")
	if inAPI && bytes.Contains(src, []byte(crScheme)) {
		return fixGroupVersionInfo(src)
	}
	if inAPI {
		src = bytes.ReplaceAll(src, []byte(crRegister), []byte(appendObjects))
	}
	if !bytes.Contains(src, []byte(scaffoldedAPIPath)) && !crdBases.Match(src) {
		return src, nil
	}
	out := bytes.ReplaceAll(src, []byte(scaffoldedAPIPath), []byte(apiModulePath))
	out = crdBases.ReplaceAll(out, []byte(`"api", "crds"`))
	out, err := dedupeImports(out)
	if err != nil {
		return nil, err
	}
	out, err = dedupeAddToScheme(out)
	if err != nil {
		return nil, err
	}
	return format.Source(out)
}

// fixGroupVersionInfo rewrites kubebuilder's groupversion_info.go, which
// registers the kinds with controller-runtime, in the style of the api
// module's.
func fixGroupVersionInfo(src []byte) ([]byte, error) {
	gv := groupVersion.Find(src)
	start := bytes.Index(src, []byte("\nimport ("))
	if gv == nil || start < 0 {
		return nil, fmt.Errorf("a groupversion_info.go that imports %s but isn't kubebuilder's", crScheme)
	}
	out := append(append([]byte(nil), src[:start+1]...), fmt.Sprintf(groupVersionInfo, gv)...)
	return format.Source(out)
}

// edit replaces src[start:end] with text.
type edit struct {
	start, end int
	text       string
}

func apply(src []byte, edits []edit) []byte {
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := append([]byte(nil), src...)
	for _, e := range edits {
		out = append(out[:e.start], append([]byte(e.text), out[e.end:]...)...)
	}
	return out
}

// lineRange is the byte range of the whole lines from pos to end, newline
// included.
func lineRange(fset *token.FileSet, src []byte, pos, end token.Pos) (int, int) {
	start := fset.Position(pos).Offset
	for start > 0 && src[start-1] != '\n' {
		start--
	}
	stop := fset.Position(end).Offset
	for stop < len(src) && src[stop] != '\n' {
		stop++
	}
	if stop < len(src) {
		stop++
	}
	return start, stop
}

func importName(spec *ast.ImportSpec) (string, string) {
	p, _ := strconv.Unquote(spec.Path.Value)
	if spec.Name != nil {
		return spec.Name.Name, p
	}
	return path.Base(p), p
}

// dedupeImports keeps one import of each path: the name the file uses most,
// which is the existing one, as kubebuilder's uses only its own lines. The
// other names' uses are renamed to it.
//
// Kubebuilder names an import <group><version> whatever the file already
// imports under that name: corev1 for core.openeverest.io/v1 next to
// k8s.io/api/core/v1's corev1. Such a name can't be kept, and only the uses
// kubebuilder writes for it, X.AddToScheme, are renamed: the others are the
// other package's.
func dedupeImports(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	uses := map[string]int{}
	forEachQualifier(f, func(id *ast.Ident, _ string) { uses[id.Name]++ })
	paths := map[string]map[string]bool{}
	for _, spec := range f.Imports {
		n, p := importName(spec)
		if paths[n] == nil {
			paths[n] = map[string]bool{}
		}
		paths[n][p] = true
	}
	shared := func(s *ast.ImportSpec) bool {
		n, _ := importName(s)
		return len(paths[n]) > 1
	}

	var edits []edit
	rename := map[string]string{}
	onlyAddToScheme := map[string]bool{}
	for _, specs := range importsByPath(f) {
		if len(specs) < 2 {
			continue
		}
		keep := keptImport(specs, uses, shared)
		keepName, _ := importName(keep)
		for _, s := range specs {
			if s == keep {
				continue
			}
			start, end := lineRange(fset, src, s.Pos(), s.End())
			edits = append(edits, edit{start, end, ""})
			if n, _ := importName(s); n != keepName {
				rename[n] = keepName
				onlyAddToScheme[n] = shared(s)
			}
		}
	}
	if len(edits) == 0 {
		return src, nil
	}
	forEachQualifier(f, func(id *ast.Ident, sel string) {
		to, ok := rename[id.Name]
		if !ok || onlyAddToScheme[id.Name] && sel != "AddToScheme" {
			return
		}
		edits = append(edits, edit{fset.Position(id.Pos()).Offset, fset.Position(id.End()).Offset, to})
	})
	return apply(src, edits), nil
}

// keptImport picks, of the imports of one path, the one whose name the file
// uses most, among those whose name no other path's import has.
func keptImport(specs []*ast.ImportSpec, uses map[string]int, shared func(*ast.ImportSpec) bool) *ast.ImportSpec {
	var keep *ast.ImportSpec
	keepUses := -1
	for _, s := range specs {
		n, _ := importName(s)
		if !shared(s) && uses[n] > keepUses {
			keep, keepUses = s, uses[n]
		}
	}
	if keep == nil {
		return specs[0]
	}
	return keep
}

// importsByPath groups the named imports of f by path, in the order of
// their first import.
func importsByPath(f *ast.File) [][]*ast.ImportSpec {
	index := map[string]int{}
	var groups [][]*ast.ImportSpec
	for _, spec := range f.Imports {
		name, p := importName(spec)
		if name == "_" || name == "." {
			continue
		}
		i, seen := index[p]
		if !seen {
			i = len(groups)
			index[p] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], spec)
	}
	return groups
}

// forEachQualifier calls fn with X and Sel of every selector X.Sel in f whose X
// is a name, such as a package name.
func forEachQualifier(f *ast.File, fn func(id *ast.Ident, sel string)) {
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				fn(id, sel.Sel.Name)
			}
		}
		return true
	})
}

// dedupeAddToScheme drops an AddToScheme statement that repeats an earlier
// one in the same block, which dedupeImports leaves when a new kind joins an
// existing group.
func dedupeAddToScheme(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var edits []edit
	ast.Inspect(f, func(n ast.Node) bool {
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		seen := map[string]bool{}
		for _, stmt := range block.List {
			es, ok := stmt.(*ast.ExprStmt)
			if !ok {
				continue
			}
			text := string(src[fset.Position(es.Pos()).Offset:fset.Position(es.End()).Offset])
			if !strings.Contains(text, ".AddToScheme(") {
				continue
			}
			if seen[text] {
				start, end := lineRange(fset, src, es.Pos(), es.End())
				edits = append(edits, edit{start, end, ""})
			}
			seen[text] = true
		}
		return true
	})
	return apply(src, edits), nil
}
