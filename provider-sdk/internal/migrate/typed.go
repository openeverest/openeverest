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
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

// field is a field of a type of an API group, by the name it had before v1.
type field struct{ group, typ, name string }

// renamedFields are the fields the v1 API renamed and kept the type of.
var renamedFields = map[field]string{
	{"core", "Service", "ServiceType"}:                         "Type",
	{"backup", "BackupStatus", "LastObservedGeneration"}:       "ObservedGeneration",
	{"backup", "RestoreStatus", "LastObservedGeneration"}:      "ObservedGeneration",
	{"backup", "BackupImportStatus", "LastObservedGeneration"}: "ObservedGeneration",
}

// enumFields are the bool fields the v1 API replaced by an enum: a literal
// in a composite literal becomes the constant of the enum, or the field is
// dropped when that is what an omitted field means.
var enumFields = map[field]struct {
	to          string
	true, false string // constants of the group; "" drops the field
	read        string // what reads the field now
}{
	{"core", "ConnectionTLS", "Required"}: {
		to: "Mode", true: "ConnectionTLSRequired",
		read: "Mode == ConnectionTLSRequired (a mode a client does not know counts as Required)",
	},
	{"core", "ComponentVersion", "Deprecated"}: {
		to: "Stage", true: "ComponentVersionStageDeprecated",
		read: "Stage == ComponentVersionStageDeprecated",
	},
	{"backup", "BackupClassSpec", "SupportsImport"}: {
		to: "BackupImport", true: "BackupCapabilitySupported",
		read: "SupportsImport()",
	},
	{"backup", "ProviderManagedSpec", "SupportsPITR"}: {
		to: "PITR", true: "BackupCapabilitySupported",
		read: "PITR == BackupCapabilitySupported, or BackupClassSpec.SupportsPITR()",
	},
	{"extensions", "PluginSpec", "Enabled"}: {
		to: "State", true: "PluginStateEnabled", false: "PluginStateDisabled",
		read: "IsEnabled()",
	},
}

// presenceFields are the bool fields the v1 API replaced by a pointer to an
// empty struct, set when the requirement holds, with the name of that struct.
var presenceFields = map[field]string{
	{"monitoring", "SourceRequirements", "Metrics"}:    "MetricsRequirement",
	{"monitoring", "SourceRequirements", "Connection"}: "ConnectionRequirement",
	{"monitoring", "SourceRequirements", "Logs"}:       "LogsRequirement",
}

// retypedFields are the fields the v1 API kept the name of and gave another
// type, which the migration can't convert, with what to do.
var retypedFields = map[field]string{
	{"backup", "BackupStatus", "Size"}: "it is a *resource.Quantity in the v1 API (k8s.io/apimachinery/pkg/api/resource), such as resource.NewQuantity(bytes, resource.BinarySI)",
	// The runtime reflects it onto BackupStatus.Size.
	{runtimeGroup, "BackupExecutionStatus", "Size"}: "it is a *resource.Quantity, as BackupStatus.Size is in the v1 API (k8s.io/apimachinery/pkg/api/resource), such as resource.NewQuantity(bytes, resource.BinarySI)",
}

// runtimeGroup stands for provider-runtime's controller package in the
// tables, for the types that carry an API field's type. Only the fields the
// tables name are migrated there: the rest of provider-runtime is not an API
// group.
const runtimeGroup = "provider-runtime"

// readMethods are the bool fields whose reads the migration rewrites into a
// call of the method that replaced them.
var readMethods = map[field]string{
	{"backup", "BackupClassSpec", "SupportsImport"}: "SupportsImport",
	{"extensions", "PluginSpec", "Enabled"}:         "IsEnabled",
}

// typedResult is the outcome of the migration of the fields of the API types,
// which needs the types of the module.
type typedResult struct {
	files      map[string][]byte
	notes      map[string][]string
	apiChanges []Problem
	// compatTLS is true when a file calls openeverestcompat.ConnectionTLSMode.
	compatTLS bool
	warnings  []string
}

// migrateFields loads the packages of the module in dir with their types and
// rewrites the uses of the fields the v1 API renamed or replaced, and reports
// the uses of the fields and identifiers it no longer has. It needs the module
// to load: its requirements must be complete, as after go mod tidy.
func migrateFields(dir, modulePath string) *typedResult {
	res := &typedResult{files: map[string][]byte{}, notes: map[string][]string{}}
	cfg := &packages.Config{
		Dir:   dir,
		Mode:  packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		res.warnings = append(res.warnings, fmt.Sprintf("the fields the v1 API renamed were not migrated, since the module does not load: %v. "+
			"Run provider-sdk migrate again after go mod tidy", err))
		return res
	}
	// The go command reports the files by their path with no symbolic link,
	// as a temporary directory of macOS has.
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	seen := map[string]bool{}
	var unloaded []string
	for _, pkg := range pkgs {
		// A package that does not compile, as one that uses a renamed field
		// does not, carries the compiler's errors as a ListError, but loads
		// with its types. One whose imports cannot be resolved does not.
		if pkg.TypesInfo == nil || len(pkg.Syntax) == 0 || slices.ContainsFunc(pkg.Errors, unresolved) || !importsAPI(pkg) {
			if !slices.Contains(unloaded, pkg.PkgPath) && !strings.HasSuffix(pkg.ID, ".test") {
				unloaded = append(unloaded, pkg.PkgPath)
			}
			continue
		}
		for i, f := range pkg.Syntax {
			if i >= len(pkg.CompiledGoFiles) {
				break
			}
			name := pkg.CompiledGoFiles[i]
			if resolved, err := filepath.EvalSymlinks(name); err == nil {
				name = resolved
			}
			rel, err := filepath.Rel(abs, name)
			if err != nil || strings.HasPrefix(rel, "..") || seen[rel] {
				continue
			}
			seen[rel] = true
			rel = filepath.ToSlash(rel)
			t := &typedFile{
				fileMigrator: fileMigrator{fset: pkg.Fset, f: f, rel: rel, compatPath: modulePath + "/" + compatDir, res: &goFile{}, noted: map[string]bool{}},
				info:         pkg.TypesInfo,
				errLines:     errorLines(pkg, pkg.CompiledGoFiles[i]),
			}
			t.run()
			res.apiChanges = append(res.apiChanges, t.res.apiChanges...)
			if !t.res.changed {
				continue
			}
			ast.SortImports(pkg.Fset, f)
			var buf bytes.Buffer
			if err := format.Node(&buf, pkg.Fset, f); err != nil {
				res.warnings = append(res.warnings, fmt.Sprintf("%s: cannot print the migrated file, so its fields were not migrated: %v", rel, err))
				continue
			}
			out := buf.Bytes()
			if t.callsCompat {
				res.compatTLS = true
				out = groupLocalImport(out, modulePath, t.compatPath)
			}
			res.files[rel] = out
			res.notes[rel] = t.res.notes
		}
	}
	if len(unloaded) > 0 {
		res.warnings = append(res.warnings, fmt.Sprintf("the fields the v1 API renamed were not migrated in %s, which do not load. "+
			"Fix what go build reports there, then run provider-sdk migrate again", strings.Join(unloaded, ", ")))
	}
	return res
}

// unresolved reports whether e is an error of the go command that leaves the
// types of the package incomplete: a module or a checksum is missing.
func unresolved(e packages.Error) bool {
	if e.Kind != packages.ListError {
		return false
	}
	for _, s := range []string{"no required module provides", "missing go.sum entry", "updates to go.mod needed", "cannot find module", "go: "} {
		if strings.Contains(e.Msg, s) {
			return true
		}
	}
	return false
}

// importsAPI reports whether the type checker has the types of every API
// package the files of pkg import: one it could not import is incomplete.
func importsAPI(pkg *packages.Package) bool {
	for _, f := range pkg.Syntax {
		for _, spec := range f.Imports {
			if _, ok := apiGroupOf(importPath(spec)); !ok {
				continue
			}
			if name := pkg.TypesInfo.PkgNameOf(spec); name == nil || !name.Imported().Complete() {
				return false
			}
		}
	}
	return true
}

// typedFile migrates the fields of one file, with the types of its package.
type typedFile struct {
	fileMigrator

	info        *types.Info
	callsCompat bool
	// done are the selectors already migrated, which the walk reaches again.
	done map[ast.Node]bool
	// errLines are the lines of the file the type checker reports an error on.
	errLines map[int]bool
}

// errorLines returns the lines of the file name of pkg that the type checker
// reports an error on.
func errorLines(pkg *packages.Package, name string) map[int]bool {
	lines := map[int]bool{}
	for _, e := range pkg.TypeErrors {
		if p := e.Fset.Position(e.Pos); p.Filename == name {
			lines[p.Line] = true
		}
	}
	return lines
}

// failsAt reports whether the type checker reports an error on the line of pos.
func (t *typedFile) failsAt(pos token.Pos) bool {
	return t.errLines[t.fset.Position(pos).Line]
}

// dropRepeatedTest drops the last test of a chain of && or || that repeats
// the test before it, as x.LoadBalancerService != nil &&
// x.LoadBalancerService.SourceRanges != nil becomes once both are a test of
// x.LoadBalancerSourceRanges.
func (t *typedFile) dropRepeatedTest(c *astutil.Cursor, b *ast.BinaryExpr) {
	if b.Op != token.LAND && b.Op != token.LOR {
		return
	}
	last := b.X
	for {
		inner, ok := last.(*ast.BinaryExpr)
		if !ok || inner.Op != b.Op {
			break
		}
		last = inner.Y
	}
	if !t.isRangesTest(b.Y) || !t.isRangesTest(last) || t.render(b.Y) != t.render(last) {
		return
	}
	c.Replace(b.X)
}

// isRangesTest reports whether e is a comparison of x.LoadBalancerSourceRanges
// with nil the migration wrote.
func (t *typedFile) isRangesTest(e ast.Expr) bool {
	b, ok := e.(*ast.BinaryExpr)
	if !ok || (b.Op != token.NEQ && b.Op != token.EQL) {
		return false
	}
	sel, ok := b.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "LoadBalancerSourceRanges" && t.info.Selections[sel] == nil
}

func (t *typedFile) render(e ast.Expr) string {
	var buf bytes.Buffer
	if err := format.Node(&buf, t.fset, e); err != nil {
		return ""
	}
	return buf.String()
}

// notPresent rewrites !x.f, where f is a presence field that was a bool, to
// x.f == nil.
func (t *typedFile) notPresent(c *astutil.Cursor, u *ast.UnaryExpr) {
	sel, ok := u.X.(*ast.SelectorExpr)
	if u.Op != token.NOT || !ok || t.info.Selections[sel] == nil {
		return
	}
	group, typ, ok := apiType(t.info.TypeOf(sel.X))
	if !ok {
		return
	}
	if _, ok := presenceFields[field{group, typ, sel.Sel.Name}]; !ok {
		return
	}
	c.Replace(&ast.BinaryExpr{X: sel, Op: token.EQL, OpPos: sel.End(), Y: ident("nil", sel.End())})
	t.note(fmt.Sprintf("tests %s.%s for presence, which was a bool", typ, sel.Sel.Name))
}

// resolvedSelector migrates x.f, a field the v1 API kept and changed the type
// of: a presence field read as a bool, or a field it can't convert, which
// it reports where the type checker fails.
func (t *typedFile) resolvedSelector(c *astutil.Cursor, sel *ast.SelectorExpr) {
	group, typ, ok := apiType(t.info.TypeOf(sel.X))
	if !ok {
		return
	}
	f := field{group, typ, sel.Sel.Name}
	if method, ok := readMethods[f]; ok && method == f.name && t.info.Selections[sel].Kind() == types.MethodVal && t.failsAt(sel.Pos()) {
		// The field became a method of the same name: x.f reads a method
		// value now, unless it is called.
		if call, isCall := c.Parent().(*ast.CallExpr); !isCall || call.Fun != sel {
			c.Replace(&ast.CallExpr{Fun: sel, Lparen: sel.End(), Rparen: sel.End()})
			t.note(fmt.Sprintf("calls %s.%s(), which replaced the field %s", typ, method, f.name))
		}
		return
	}
	if what, ok := retypedFields[f]; ok && t.failsAt(sel.Pos()) {
		t.apiChange(sel.Pos(), "%s.%s: %s", typ, f.name, what)
		return
	}
	if _, ok := presenceFields[f]; !ok {
		return
	}
	isNil := func(op token.Token) ast.Expr {
		return &ast.BinaryExpr{X: sel, Op: op, OpPos: sel.End(), Y: ident("nil", sel.End())}
	}
	switch p := c.Parent().(type) {
	case *ast.IfStmt:
		if c.Name() == "Cond" {
			c.Replace(isNil(token.NEQ))
			t.note(fmt.Sprintf("tests %s.%s for presence, which was a bool", typ, f.name))
		}
	case *ast.BinaryExpr:
		if p.Op == token.LAND || p.Op == token.LOR {
			c.Replace(isNil(token.NEQ))
			t.note(fmt.Sprintf("tests %s.%s for presence, which was a bool", typ, f.name))
		}
	case *ast.AssignStmt:
		if c.Name() == "Lhs" && t.failsAt(sel.Pos()) {
			t.apiChange(sel.Pos(), "%s.%s is a *%s in the v1 API, set when the requirement holds", typ, f.name, presenceFields[f])
		}
	}
}

// apiType returns the group and name of the named type of an API group t is,
// or points to.
func apiType(t types.Type) (group, name string, ok bool) {
	if t == nil {
		return "", "", false
	}
	if p, isPtr := t.Underlying().(*types.Pointer); isPtr {
		t = p.Elem()
	}
	named, isNamed := types.Unalias(t).(*types.Named)
	if !isNamed || named.Obj().Pkg() == nil {
		return "", "", false
	}
	if named.Obj().Pkg().Path() == RuntimeModule+"/controller" {
		return runtimeGroup, named.Obj().Name(), true
	}
	group, ok = apiGroupOf(named.Obj().Pkg().Path())
	return group, named.Obj().Name(), ok
}

func (t *typedFile) run() {
	t.done = map[ast.Node]bool{}
	// Composite literals are migrated before their elements are walked, so
	// that the walk skips a value the migration dropped, such as a
	// LoadBalancerService literal folded into its source ranges.
	astutil.Apply(t.f, func(c *astutil.Cursor) bool {
		if lit, ok := c.Node().(*ast.CompositeLit); ok {
			t.composite(lit)
		}
		return true
	}, func(c *astutil.Cursor) bool {
		switch n := c.Node().(type) {
		case *ast.SelectorExpr:
			t.selector(c, n)
		case *ast.UnaryExpr:
			t.notPresent(c, n)
		case *ast.BinaryExpr:
			t.dropRepeatedTest(c, n)
		case *ast.BasicLit:
			t.recasedValue(n)
		}
		return true
	})
}

// recasedEnums are the enum types whose values the v1 API recased, with the
// old values. A string literal of one of them compiles still, and the API
// server rejects it.
var recasedEnums = map[[2]string][]string{
	{"core", "BackupScheduleRetentionType"}: {"count", "time"},
	{"backup", "RecoveryTarget"}:            {"date", "latest"},
}

// recasedValue writes a string literal of an enum type the v1 API recased,
// such as RecoveryTarget: "latest", in PascalCase.
func (t *typedFile) recasedValue(lit *ast.BasicLit) {
	if lit.Kind != token.STRING {
		return
	}
	group, typ, ok := apiType(t.info.TypeOf(lit))
	if !ok {
		return
	}
	old, ok := recasedEnums[[2]string{group, typ}]
	if !ok {
		return
	}
	v, err := strconv.Unquote(lit.Value)
	if err != nil || !slices.Contains(old, v) {
		return
	}
	lit.Value = strconv.Quote(strings.ToUpper(v[:1]) + v[1:])
	t.note(fmt.Sprintf("writes the %s %q in PascalCase, as the v1 API does", typ, v))
}

// pkgName returns the name the file refers to the API package of group by,
// importing it when the file does not.
func (t *typedFile) pkgName(group string) string {
	pkg := apiPackage(group)
	if spec := t.importOf(pkg); spec != nil {
		if spec.Name != nil {
			return spec.Name.Name
		}
		return newAPIVersion
	}
	return t.addImport(pkg, t.freeName(coreAliases[group], pkg))
}

func ident(name string, pos token.Pos) *ast.Ident { return &ast.Ident{Name: name, NamePos: pos} }

// selector migrates x.f, a selector the type checker could not resolve.
func (t *typedFile) selector(c *astutil.Cursor, sel *ast.SelectorExpr) {
	if t.done[sel] {
		return
	}
	if t.info.Selections[sel] != nil {
		t.resolvedSelector(c, sel)
		return
	}
	if t.info.Uses[sel.Sel] != nil {
		return
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		if pn, ok := t.info.Uses[id].(*types.PkgName); ok {
			if group, isAPI := apiGroupOf(pn.Imported().Path()); isAPI {
				if what, removed := removedIdents[group][sel.Sel.Name]; removed {
					t.apiChange(sel.Pos(), "uses %s.%s, which the v1 API removed: %s", id.Name, sel.Sel.Name, what)
				} else {
					t.apiChange(sel.Pos(), "uses %s.%s, which the v1 API does not have; see the entries for extensions in api/contract/CHANGES of the release", id.Name, sel.Sel.Name)
				}
			}
			return
		}
	}
	group, typ, ok := apiType(t.info.TypeOf(sel.X))
	if !ok || group == runtimeGroup {
		return
	}
	f := field{group, typ, sel.Sel.Name}
	if to, ok := renamedFields[f]; ok {
		t.note(fmt.Sprintf("uses %s.%s, which was %s", typ, to, f.name))
		sel.Sel = ident(to, sel.Sel.Pos())
		return
	}
	write := t.isWrite(c)
	if method, ok := readMethods[f]; ok && !write {
		t.note(fmt.Sprintf("calls %s.%s(), which replaced the field %s", typ, method, f.name))
		c.Replace(&ast.CallExpr{Fun: &ast.SelectorExpr{X: sel.X, Sel: ident(method, sel.Sel.Pos())}, Rparen: sel.End()})
		return
	}
	if f == (field{"core", "Service", "LoadBalancerService"}) && t.loadBalancerService(c, sel) {
		return
	}
	if e, ok := enumFields[f]; ok {
		t.apiChange(sel.Pos(), "%s.%s is %s.%s in the v1 API; read %s", typ, f.name, typ, e.to, e.read)
		return
	}
	if f == (field{"core", "Service", "LoadBalancerService"}) {
		t.apiChange(sel.Pos(), "Service.LoadBalancerService is removed in the v1 API: its SourceRanges are Service.LoadBalancerSourceRanges")
		return
	}
	t.apiChange(sel.Pos(), "%s.%s is not in the v1 API; see the entries for extensions in api/contract/CHANGES of the release", typ, f.name)
}

// isWrite reports whether the expression at c is assigned to, incremented or
// has its address taken.
func (t *typedFile) isWrite(c *astutil.Cursor) bool {
	switch p := c.Parent().(type) {
	case *ast.AssignStmt:
		return c.Name() == "Lhs"
	case *ast.IncDecStmt:
		return true
	case *ast.UnaryExpr:
		return p.Op == token.AND
	}
	return false
}

// loadBalancerService rewrites x.LoadBalancerService.SourceRanges, and a
// comparison of x.LoadBalancerService with nil, to x.LoadBalancerSourceRanges.
// The cursor is at x.LoadBalancerService; it reports whether it rewrote it.
func (t *typedFile) loadBalancerService(c *astutil.Cursor, sel *ast.SelectorExpr) bool {
	ranges := &ast.SelectorExpr{X: sel.X, Sel: ident("LoadBalancerSourceRanges", sel.Sel.Pos())}
	switch p := c.Parent().(type) {
	case *ast.SelectorExpr:
		if p.Sel.Name != "SourceRanges" || c.Name() != "X" {
			return false
		}
		// Rewritten in place: the cursor is at the operand of p.
		p.X, p.Sel = sel.X, ranges.Sel
		t.done[p] = true
		t.note("uses Service.LoadBalancerSourceRanges, which was LoadBalancerService.SourceRanges")
		return true
	case *ast.BinaryExpr:
		other := p.Y
		if c.Name() == "Y" {
			other = p.X
		}
		if (p.Op != token.EQL && p.Op != token.NEQ) || !t.isNil(other) {
			return false
		}
		c.Replace(ranges)
		t.note("uses Service.LoadBalancerSourceRanges, which was LoadBalancerService.SourceRanges")
		return true
	}
	return false
}

func (t *typedFile) isNil(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "nil" && t.info.Uses[id] == types.Universe.Lookup("nil")
}

// boolLiteral returns the value of e when it is the constant true or false.
func (t *typedFile) boolLiteral(e ast.Expr) (value, ok bool) {
	id, isIdent := e.(*ast.Ident)
	if !isIdent {
		return false, false
	}
	switch t.info.Uses[id] {
	case types.Universe.Lookup("true"):
		return true, true
	case types.Universe.Lookup("false"):
		return false, true
	}
	return false, false
}

// composite migrates the keys of a composite literal of an API type that the
// type checker could not resolve.
func (t *typedFile) composite(lit *ast.CompositeLit) {
	group, typ, ok := apiType(t.info.TypeOf(lit))
	if !ok {
		return
	}
	elts := lit.Elts[:0:0]
	changed := false
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			elts = append(elts, elt)
			continue
		}
		key, isIdent := kv.Key.(*ast.Ident)
		if !isIdent {
			elts = append(elts, elt)
			continue
		}
		if t.info.Uses[key] != nil {
			keep, rewritten := t.resolvedField(field{group, typ, key.Name}, kv)
			changed = changed || rewritten
			if keep {
				elts = append(elts, elt)
			}
			continue
		}
		if group == runtimeGroup {
			elts = append(elts, kv)
			continue
		}
		f := field{group, typ, key.Name}
		keep, rewritten := t.compositeField(f, kv, key)
		changed = changed || rewritten
		if keep {
			elts = append(elts, kv)
		}
	}
	if changed {
		lit.Elts = elts
	}
}

// resolvedField migrates the element kv of a composite literal, a field the
// v1 API kept and changed the type of. It reports whether to keep the
// element and whether it changed it.
func (t *typedFile) resolvedField(f field, kv *ast.KeyValueExpr) (keep, changed bool) {
	if what, ok := retypedFields[f]; ok && t.failsAt(kv.Value.Pos()) {
		t.apiChange(kv.Pos(), "%s.%s: %s", f.typ, f.name, what)
		return true, false
	}
	req, ok := presenceFields[f]
	if !ok {
		return true, false
	}
	value, isLiteral := t.boolLiteral(kv.Value)
	switch {
	case !isLiteral:
		if t.failsAt(kv.Value.Pos()) {
			t.apiChange(kv.Pos(), "%s.%s is a *%s in the v1 API, set when the requirement holds", f.typ, f.name, req)
		}
		return true, false
	case !value:
		t.note(fmt.Sprintf("drops %s.%s: false, which an unset %s means", f.typ, f.name, f.name))
		return false, true
	}
	pos := kv.Value.Pos()
	kv.Value = &ast.UnaryExpr{Op: token.AND, OpPos: pos, X: &ast.CompositeLit{
		Type: &ast.SelectorExpr{X: ident(t.pkgName(f.group), pos), Sel: ident(req, pos)}, Lbrace: pos, Rbrace: pos,
	}}
	t.note(fmt.Sprintf("sets %s.%s to a %s, which was a bool", f.typ, f.name, req))
	return true, true
}

// compositeField migrates the element kv of a composite literal, the field f.
// It reports whether to keep the element and whether it changed it.
func (t *typedFile) compositeField(f field, kv *ast.KeyValueExpr, key *ast.Ident) (keep, changed bool) {
	if to, ok := renamedFields[f]; ok {
		kv.Key = ident(to, key.Pos())
		t.note(fmt.Sprintf("sets %s.%s, which was %s", f.typ, to, f.name))
		return true, true
	}
	if e, ok := enumFields[f]; ok {
		value, isLiteral := t.boolLiteral(kv.Value)
		constant := e.false
		if value {
			constant = e.true
		}
		switch {
		case isLiteral && constant == "":
			t.note(fmt.Sprintf("drops %s.%s: false, which an omitted %s means", f.typ, f.name, e.to))
			return false, true
		case isLiteral:
			kv.Key = ident(e.to, key.Pos())
			kv.Value = &ast.SelectorExpr{X: ident(t.pkgName(f.group), kv.Value.Pos()), Sel: ident(constant, kv.Value.Pos())}
			t.note(fmt.Sprintf("sets %s.%s, which replaced %s", f.typ, e.to, f.name))
			return true, true
		case f == field{"core", "ConnectionTLS", "Required"}:
			compat := t.addImport(t.compatPath, compatName)
			kv.Key = ident(e.to, key.Pos())
			kv.Value = &ast.CallExpr{Fun: &ast.SelectorExpr{X: ident(compat, kv.Value.Pos()), Sel: ident("ConnectionTLSMode", kv.Value.Pos())}, Args: []ast.Expr{kv.Value}}
			t.callsCompat = true
			t.note(fmt.Sprintf("sets ConnectionTLS.Mode with %s.ConnectionTLSMode, which replaced Required", compat))
			return true, true
		}
		t.apiChange(kv.Pos(), "%s.%s is %s.%s in the v1 API: set it to %s.%s or leave it out", f.typ, f.name, f.typ, e.to, f.group, e.true)
		return true, false
	}
	if f == (field{"core", "Service", "LoadBalancerService"}) {
		if v, drop, ok := t.sourceRangesOf(kv.Value); ok {
			if drop {
				t.note("drops an empty Service.LoadBalancerService")
				return false, true
			}
			kv.Key, kv.Value = ident("LoadBalancerSourceRanges", key.Pos()), v
			t.note("sets Service.LoadBalancerSourceRanges, which was LoadBalancerService.SourceRanges")
			return true, true
		}
		t.apiChange(kv.Pos(), "Service.LoadBalancerService is removed in the v1 API: set Service.LoadBalancerSourceRanges")
		return true, false
	}
	t.apiChange(kv.Pos(), "%s has no field %s in the v1 API; see the entries for extensions in api/contract/CHANGES of the release", f.typ, f.name)
	return true, false
}

// sourceRangesOf returns the SourceRanges of e, a LoadBalancerService
// composite literal or a pointer to one with no other field, or drop when it
// sets none.
func (t *typedFile) sourceRangesOf(e ast.Expr) (v ast.Expr, drop, ok bool) {
	if u, isAddr := e.(*ast.UnaryExpr); isAddr && u.Op == token.AND {
		e = u.X
	}
	lit, isLit := e.(*ast.CompositeLit)
	if !isLit {
		return nil, false, false
	}
	switch len(lit.Elts) {
	case 0:
		return nil, true, true
	case 1:
		if kv, isKV := lit.Elts[0].(*ast.KeyValueExpr); isKV {
			if key, isIdent := kv.Key.(*ast.Ident); isIdent && key.Name == "SourceRanges" {
				return kv.Value, false, true
			}
		}
	}
	return nil, false, false
}

// qualifiedPath matches a type the type checker qualifies with the path of
// its package, as "example.com/api/v1".Type, and its package name.
var qualifiedPath = regexp.MustCompile(`"(?:[^"\s]*/)?([^"/\s]+)"\.`)

// buildErrors loads the packages of the module in dir, as the migration
// left them, and returns the type errors the go command would fail the build
// on, one per line, except on the lines of reported: the uses of what the v1
// API changed that no rule of the migration covers, such as a field of
// provider-runtime it removed, so that the migration never reports nothing
// to fix while the build fails.
func buildErrors(dir string, reported []Problem) []Problem {
	cfg := &packages.Config{
		Dir:   dir,
		Mode:  packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedTypes,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	seen := map[string]bool{}
	for _, p := range reported {
		seen[p.Pos] = true
	}
	var res []Problem
	for _, pkg := range pkgs {
		if slices.ContainsFunc(pkg.Errors, unresolved) {
			continue
		}
		for _, e := range pkg.TypeErrors {
			p := e.Fset.Position(e.Pos)
			name := p.Filename
			if resolved, err := filepath.EvalSymlinks(name); err == nil {
				name = resolved
			}
			rel, err := filepath.Rel(abs, name)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			pos := fmt.Sprintf("%s:%d", filepath.ToSlash(rel), p.Line)
			if seen[pos] {
				continue
			}
			seen[pos] = true
			msg := qualifiedPath.ReplaceAllString(e.Msg, "$1.")
			res = append(res, Problem{Pos: pos, Message: "the build fails here: " + msg +
				"; see the entries for extensions in api/contract/CHANGES of the release"})
		}
	}
	return res
}
