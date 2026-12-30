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

package migrate

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
)

// compatName is the name of the package of helpers the migration writes into
// a provider that calls the removed provider-runtime helpers.
const compatName = "openeverestcompat"

// goFile is the outcome of migrating one Go file.
type goFile struct {
	// out is the migrated source, when changed.
	out     []byte
	changed bool
	notes   []string
	// problems are what the migration could not do, which the user must.
	problems []Problem
	// apiChanges are the changes of the v1 API the migration could not make.
	apiChanges []Problem
	// references are string literals that name an old module, to review.
	references []Problem
	// modules are the new modules the migrated file imports.
	modules map[string]bool
	// callsBackupStorageS3 and callsNewS3Client report whether the file calls
	// the helpers of the compat package.
	callsBackupStorageS3, callsNewS3Client bool
}

// fileMigrator migrates the Go file rel, parsed into f.
type fileMigrator struct {
	fset       *token.FileSet
	f          *ast.File
	rel        string
	compatPath string
	version    string
	res        *goFile
	noted      map[string]bool
}

// migrateGoFile migrates the source src of the Go file rel of the module
// modulePath. version is the version of the new modules.
func migrateGoFile(rel string, src []byte, modulePath, version string) *goFile {
	compatPath := modulePath + "/" + compatDir
	res := &goFile{modules: map[string]bool{}}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		res.problems = append(res.problems, Problem{Pos: rel, Message: fmt.Sprintf("cannot parse it, so it was not migrated: %v", err)})
		return res
	}
	m := &fileMigrator{fset: fset, f: f, rel: rel, compatPath: compatPath, version: version, res: res, noted: map[string]bool{}}
	m.imports()
	m.commonLabels()
	m.storageHelpers()
	m.apiVersionNames()
	m.groupVersionLiterals()
	m.generateDirectives()
	m.stringReferences()

	for _, spec := range f.Imports {
		if mod, ok := moduleOf(importPath(spec)); ok {
			res.modules[mod] = true
		}
	}
	if !res.changed {
		return res
	}
	ast.SortImports(fset, f)
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		res.problems = append(res.problems, Problem{Pos: rel, Message: fmt.Sprintf("cannot print the migrated file, so it was not migrated: %v", err)})
		res.changed = false
		return res
	}
	res.out = buf.Bytes()
	if res.callsBackupStorageS3 || res.callsNewS3Client {
		res.out = groupLocalImport(res.out, modulePath, compatPath)
	}
	return res
}

// groupLocalImport moves the import of pkg, a package of the module
// modulePath, into a group of its own at the end of the import block of src,
// when no other import of that module has one: astutil adds an import to the
// group whose paths share the longest prefix with it, which is a group of
// third-party packages when the file imports no package of its module.
func groupLocalImport(src []byte, modulePath, pkg string) []byte {
	lines := strings.Split(string(src), "\n")
	start := slices.Index(lines, "import (")
	if start < 0 {
		return src
	}
	end := -1
	for i := start + 1; i < len(lines); i++ {
		if lines[i] == ")" {
			end = i
			break
		}
	}
	if end < 0 {
		return src
	}
	at := -1
	quoted := strconv.Quote(pkg)
	for i := start + 1; i < end; i++ {
		line := strings.TrimSpace(lines[i])
		switch {
		case strings.HasSuffix(line, quoted):
			at = i
		case strings.Contains(line, `"`+modulePath+`/`) || strings.Contains(line, `"`+modulePath+`"`):
			return src
		}
	}
	if at < 0 || (lines[at-1] == "" && at+1 == end) {
		return src
	}
	moved := lines[at]
	rest := slices.Concat(lines[:at], lines[at+1:end], []string{"", moved}, lines[end:])
	out, err := format.Source([]byte(strings.Join(rest, "\n")))
	if err != nil {
		return src
	}
	return out
}

func (m *fileMigrator) note(s string) {
	m.res.changed = true
	if !m.noted[s] {
		m.noted[s] = true
		m.res.notes = append(m.res.notes, s)
	}
}

func (m *fileMigrator) problem(pos token.Pos, format string, args ...any) {
	m.res.problems = append(m.res.problems, Problem{
		Pos:     fmt.Sprintf("%s:%d", m.rel, m.fset.Position(pos).Line),
		Message: fmt.Sprintf(format, args...),
	})
}

func importPath(spec *ast.ImportSpec) string {
	p, err := strconv.Unquote(spec.Path.Value)
	if err != nil {
		return ""
	}
	return p
}

// localName returns the name the file refers to the package of spec by.
func localName(spec *ast.ImportSpec) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	return defaultName(importPath(spec))
}

// importOf returns the import of pkg in the file, if any.
func (m *fileMigrator) importOf(pkg string) *ast.ImportSpec {
	for _, spec := range m.f.Imports {
		if importPath(spec) == pkg {
			return spec
		}
	}
	return nil
}

// nameTaken reports whether the file imports a package other than pkg by
// the name name.
func (m *fileMigrator) nameTaken(name, pkg string) bool {
	for _, spec := range m.f.Imports {
		if localName(spec) == name && importPath(spec) != pkg {
			return true
		}
	}
	return false
}

// imports rewrites the import paths of the packages that moved, and reports
// the imports of old packages that no module holds anymore.
func (m *fileMigrator) imports() {
	for _, spec := range m.f.Imports {
		old := importPath(spec)
		if !isOld(old) {
			continue
		}
		if path, _, oldName, ok := newPath(old); ok {
			if spec.Name == nil && oldName != "" && oldName != defaultName(path) {
				// Keep the name the code refers to the package by.
				spec.Name = &ast.Ident{Name: oldName, NamePos: spec.Path.Pos()}
			}
			spec.Path.Value = strconv.Quote(path)
			m.note("imports the OpenEverest modules")
			continue
		}
		if old == oldCommonPackage {
			// commonLabels rewrites the constants that moved and reports the rest.
			continue
		}
		m.problem(spec.Pos(), "imports %s, which is in no module a provider can import anymore: %s. "+
			"go build reports \"no required module provides package %s\". Copy what you use of it into your module.",
			old, whereNow(old), old)
	}
}

// whereNow says what became of an old package no module holds.
func whereNow(pkg string) string {
	switch {
	case within(pkg, OldSDKModule):
		return "provider-sdk has no importable packages; run it as `go tool provider-sdk`"
	case within(pkg, OldCoreModule+"/pkg/classgen"):
		return "classgen is the command " + SDKModule + "/cmd/classgen, run as `go tool classgen`"
	case within(pkg, OldCoreModule+"/pkg"), within(pkg, OldCoreModule+"/commands"), within(pkg, OldCoreModule+"/cmd"):
		return "core's packages moved under internal/, which only core can import"
	default:
		return "it is part of OpenEverest core, which an extension must not require"
	}
}

// isPackageRef reports whether x refers to the package the file imports as
// name: an identifier the parser resolved to no declaration of the file.
func isPackageRef(x ast.Expr, name string) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == name && id.Obj == nil
}

// uses reports whether the file refers to the package it imports as name.
func (m *fileMigrator) uses(name string) bool {
	found := false
	ast.Inspect(m.f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && isPackageRef(sel.X, name) {
			found = true
		}
		return !found
	})
	return found
}

// deleteImport removes the import spec from the file.
func (m *fileMigrator) deleteImport(spec *ast.ImportSpec) {
	name := ""
	if spec.Name != nil {
		name = spec.Name.Name
	}
	astutil.DeleteNamedImport(m.fset, m.f, name, importPath(spec))
}

// addImport imports pkg into the file, as name, and returns the name the
// file refers to it by.
func (m *fileMigrator) addImport(pkg, name string) string {
	if spec := m.importOf(pkg); spec != nil {
		return localName(spec)
	}
	if !m.nameTaken(name, pkg) {
		explicit := name
		if name == defaultName(pkg) {
			explicit = ""
		}
		astutil.AddNamedImport(m.fset, m.f, explicit, pkg)
		return name
	}
	alt := "oe" + name
	astutil.AddNamedImport(m.fset, m.f, alt, pkg)
	return alt
}

// commonLabels rewrites the uses of the labels of core's pkg/common that
// moved to the contract package, and reports the other uses of pkg/common.
func (m *fileMigrator) commonLabels() {
	spec := m.importOf(oldCommonPackage)
	if spec == nil {
		return
	}
	name := localName(spec)
	if name == "_" || name == "." {
		m.problem(spec.Pos(), "imports %s as %s, which is internal to OpenEverest core now; remove the import. "+
			"go build reports \"no required module provides package %s\".", oldCommonPackage, name, oldCommonPackage)
		return
	}
	var moved []*ast.SelectorExpr
	kept := false
	ast.Inspect(m.f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || !isPackageRef(sel.X, name) {
			return true
		}
		if _, ok := movedLabels[sel.Sel.Name]; ok {
			moved = append(moved, sel)
			return true
		}
		kept = true
		m.problem(sel.Pos(), "uses %s.%s of %s, which is internal to OpenEverest core now. "+
			"go build reports \"no required module provides package %s\". Copy the value into your module.",
			name, sel.Sel.Name, oldCommonPackage, oldCommonPackage)
		return true
	})
	if len(moved) > 0 {
		contract := m.addImport(contractPackage, contractName)
		for _, sel := range moved {
			sel.X.(*ast.Ident).Name = contract
			sel.Sel.Name = movedLabels[sel.Sel.Name]
		}
		m.note(fmt.Sprintf("uses the labels of %s from %s", oldCommonPackage, contractPackage))
	}
	if !kept {
		m.deleteImport(spec)
		m.res.changed = true
	}
}

// storageHelpers rewrites the calls of the provider-runtime helpers
// OpenEverest removed after v2.0.0-alpha.2 into calls of those of the compat
// package:
//
//	c.BackupStorageS3(bs)                  -> openeverestcompat.BackupStorageS3(c, bs)
//	controller.NewS3Client(ctx, cl, bs)    -> openeverestcompat.NewS3Client(ctx, cl, bs)
func (m *fileMigrator) storageHelpers() {
	spec := m.importOf(controllerPackage)
	if spec == nil {
		return
	}
	controller := localName(spec)
	imported := map[string]bool{}
	for _, s := range m.f.Imports {
		imported[localName(s)] = true
	}
	var storageCalls, clientCalls []*ast.CallExpr
	ast.Inspect(m.f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch {
		case sel.Sel.Name == "NewS3Client" && isPackageRef(sel.X, controller):
			clientCalls = append(clientCalls, call)
		case sel.Sel.Name == "BackupStorageS3" && len(call.Args) == 1 && !isImportedPackage(sel.X, imported):
			storageCalls = append(storageCalls, call)
		}
		return true
	})
	if len(storageCalls) == 0 && len(clientCalls) == 0 {
		return
	}
	compat := m.addImport(m.compatPath, compatName)
	for _, call := range storageCalls {
		sel := call.Fun.(*ast.SelectorExpr)
		call.Args = append([]ast.Expr{sel.X}, call.Args...)
		call.Fun = &ast.SelectorExpr{X: &ast.Ident{Name: compat, NamePos: sel.Pos()}, Sel: sel.Sel}
	}
	for _, call := range clientCalls {
		sel := call.Fun.(*ast.SelectorExpr)
		sel.X = &ast.Ident{Name: compat, NamePos: sel.X.Pos()}
	}
	if len(storageCalls) > 0 {
		m.res.callsBackupStorageS3 = true
		m.note(fmt.Sprintf("calls %s.BackupStorageS3 instead of the removed Context.BackupStorageS3", compat))
	}
	if len(clientCalls) > 0 {
		m.res.callsNewS3Client = true
		m.note(fmt.Sprintf("calls %s.NewS3Client instead of the removed controller.NewS3Client", compat))
	}
	if !m.uses(controller) {
		m.deleteImport(spec)
	}
}

// isImportedPackage reports whether x names an imported package, making
// x.BackupStorageS3 a function of that package rather than a method.
func isImportedPackage(x ast.Expr, imported map[string]bool) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Obj == nil && imported[id.Name]
}

// stringReferences records the string literals other than import paths that
// name an old module, such as a test that runs go list -m on core to read
// its CRDs.
func (m *fileMigrator) stringReferences() {
	imports := map[*ast.BasicLit]bool{}
	for _, spec := range m.f.Imports {
		imports[spec.Path] = true
	}
	ast.Inspect(m.f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || imports[lit] {
			return true
		}
		if msg := reference(lit.Value); msg != "" {
			m.res.references = append(m.res.references, Problem{
				Pos:     fmt.Sprintf("%s:%d", m.rel, m.fset.Position(lit.Pos()).Line),
				Message: msg,
			})
		}
		return true
	})
}

// generateDirectives rewrites the commands of //go:generate directives that
// moved.
func (m *fileMigrator) generateDirectives() {
	for _, group := range m.f.Comments {
		for _, c := range group.List {
			if !strings.HasPrefix(c.Text, "//go:generate ") {
				continue
			}
			text := rewriteCommands(c.Text, m.version)
			if text != c.Text {
				c.Text = text
				m.note("runs the commands of provider-sdk/v2 in //go:generate")
			}
		}
	}
}

// commandPatterns match the old commands in a command line, with a version
// suffix, as in go run <command>@<version>.
var commandPatterns = func() map[string]*regexp.Regexp {
	res := map[string]*regexp.Regexp{}
	for old := range tools {
		res[old] = regexp.MustCompile(`(^|[\s"'])` + regexp.QuoteMeta(old) + `(@[^\s"']+)?([\s"']|$)`)
	}
	return res
}()

// rewriteCommands replaces the old commands in a command line by their new
// paths, at version when the line names one.
func rewriteCommands(line, version string) string {
	for old, re := range commandPatterns {
		line = re.ReplaceAllStringFunc(line, func(match string) string {
			sub := re.FindStringSubmatch(match)
			v := ""
			if sub[2] != "" {
				v = "@" + version
			}
			return sub[1] + tools[old] + v + sub[3]
		})
	}
	return line
}
