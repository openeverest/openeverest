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
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// APIVersionsMigration is the name of the migration onto the v1 API
// versions, as .provider-sdk.yaml records it. Every OpenEverest API group
// served v1alpha1 up to 2.0.0-alpha.2 and serves v1 from 2.0.0-rc.1, renamed
// in place, with the fields the API review renamed.
const APIVersionsMigration = "openeverest-v1-apis"

// coreAliases are the names core imports the API packages by, which an
// import named after v1alpha1 takes. None is corev1, the name of
// k8s.io/api/core/v1 in most files that import both.
var coreAliases = map[string]string{
	"backup":     "backupv1",
	"common":     "commonv1",
	"core":       "oecorev1",
	"extensions": "extensionsv1",
	"monitoring": "monitoringv1",
}

// apiPackage returns the import path of the v1 package of the API group g.
func apiPackage(g string) string {
	return APIModule + "/" + g + "/" + newAPIVersion
}

// apiGroupOf returns the group of the v1 API package pkg.
func apiGroupOf(pkg string) (string, bool) {
	for _, g := range apiGroups {
		if pkg == apiPackage(g) {
			return g, true
		}
	}
	return "", false
}

// movedIdents are the package-level identifiers of an API package that
// moved to another one in v1: they keep their meaning, so the migration
// rewrites them.
var movedIdents = map[string]map[string]struct{ group, name string }{
	"backup": {
		"BackupClassProviderCompatibility": {"common", "ProviderVerdict"},
		"Compatibility":                    {"common", "Compatibility"},
		"CompatibilityCompatible":          {"common", "CompatibilityCompatible"},
		"CompatibilityPending":             {"common", "CompatibilityPending"},
		"CompatibilityIncompatible":        {"common", "CompatibilityIncompatible"},
	},
}

// removedIdents are the package-level identifiers of an API package that v1
// removed, with what replaces them. The migration of the fields reports
// their uses, after it has folded those it can, such as a LoadBalancerService
// literal.
var removedIdents = map[string]map[string]string{
	"core": {
		"LoadBalancerService": "Service.LoadBalancerSourceRanges holds the source ranges, which were LoadBalancerService.SourceRanges",
	},
	"backup": {
		"BackupClassInstanceConstraints": "BackupClass spec.instanceConstraints is removed: a provider refuses an Instance it can't back up in its Validate",
	},
}

// apiVersionNames renames the imports of the v1 API packages that are named
// after v1alpha1, as the modules migration leaves them, and the package-level
// identifiers that moved or were removed.
func (m *fileMigrator) apiVersionNames() {
	for _, spec := range m.f.Imports {
		group, ok := apiGroupOf(importPath(spec))
		if !ok || spec.Name == nil || !strings.HasSuffix(spec.Name.Name, oldAPIVersion) {
			continue
		}
		old := spec.Name.Name
		name := m.freeName(coreAliases[group], importPath(spec))
		m.renamePackage(old, name)
		spec.Name.Name = name
		m.note("imports the v1 API versions")
	}
	m.movedIdents()
}

// freeName returns name, or a variant of it, that the file refers to no
// other package or declaration by.
func (m *fileMigrator) freeName(name, pkg string) string {
	candidates := []string{name}
	if !strings.HasPrefix(name, "oe") {
		candidates = append(candidates, "oe"+name)
	}
	for i := 2; ; i++ {
		for _, c := range candidates {
			if !m.nameTaken(c, pkg) && !m.declares(c) {
				return c
			}
		}
		candidates = []string{fmt.Sprintf("%s%d", name, i)}
	}
}

// declares reports whether the file declares or uses an identifier named
// name that is not a package.
func (m *fileMigrator) declares(name string) bool {
	found := false
	ast.Inspect(m.f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name && id.Obj != nil {
			found = true
		}
		return !found
	})
	return found
}

// renamePackage makes the file refer to the package it imports as old by
// name, in code and in comments.
func (m *fileMigrator) renamePackage(old, name string) {
	ast.Inspect(m.f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && isPackageRef(sel.X, old) {
			if id, ok := sel.X.(*ast.Ident); ok {
				id.Name = name
			}
		}
		return true
	})
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(old) + `\.`)
	for _, group := range m.f.Comments {
		for _, c := range group.List {
			c.Text = re.ReplaceAllString(c.Text, name+".")
		}
	}
}

// movedIdents rewrites the uses of the identifiers that moved to another API
// package.
func (m *fileMigrator) movedIdents() {
	for _, spec := range m.f.Imports {
		group, ok := apiGroupOf(importPath(spec))
		if !ok {
			continue
		}
		name := localName(spec)
		if spec.Name == nil {
			name = newAPIVersion
		}
		if name == "_" || name == "." {
			continue
		}
		moved := movedIdents[group]
		var rewrites []*ast.SelectorExpr
		ast.Inspect(m.f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || !isPackageRef(sel.X, name) {
				return true
			}
			if _, ok := moved[sel.Sel.Name]; ok {
				rewrites = append(rewrites, sel)
			}
			return true
		})
		if len(rewrites) == 0 {
			continue
		}
		for _, sel := range rewrites {
			to := moved[sel.Sel.Name]
			pkg := apiPackage(to.group)
			alias := m.addImport(pkg, m.freeName(coreAliases[to.group], pkg))
			m.note(fmt.Sprintf("uses %s.%s, which was %s.%s", alias, to.name, name, sel.Sel.Name))
			sel.X = &ast.Ident{Name: alias, NamePos: sel.X.Pos()}
			sel.Sel.Name = to.name
		}
		if !m.uses(name) {
			m.deleteImport(spec)
		}
	}
}

// apiChange records a change of the v1 API at pos that the migration could
// not make.
func (m *fileMigrator) apiChange(pos token.Pos, format string, args ...any) {
	m.res.apiChanges = append(m.res.apiChanges, Problem{
		Pos:     fmt.Sprintf("%s:%d", m.rel, m.fset.Position(pos).Line),
		Message: fmt.Sprintf(format, args...),
	})
}

// fieldPathArgs rewrites the field names the v1 API renamed in the arguments
// of a call that builds a field path from them, such as
// path.Child("service", "serviceType") of k8s.io/apimachinery's field
// package.
func (m *fileMigrator) fieldPathArgs(call *ast.CallExpr) {
	lits := make([]string, len(call.Args))
	for i, arg := range call.Args {
		if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			lits[i], _ = strconv.Unquote(lit.Value)
		}
	}
	set := func(i int, v string) {
		call.Args[i] = &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(v), ValuePos: call.Args[i].Pos()}
	}
	for i := 0; i+1 < len(lits); i++ {
		switch {
		case lits[i] == "service" && lits[i+1] == "serviceType":
			set(i+1, "type")
		case lits[i] == "service" && lits[i+1] == "loadBalancerService" && i+2 < len(lits) && lits[i+2] == "sourceRanges":
			set(i+1, "loadBalancerSourceRanges")
			call.Args = append(call.Args[:i+2:i+2], call.Args[i+3:]...)
			lits = append(lits[:i+2:i+2], lits[i+3:]...)
		default:
			continue
		}
		m.note("names the fields of the component service the v1 API renamed")
	}
}

// The OpenEverest API groups that serve resources, by name in
// <group>.openeverest.io.
var servedGroups = []string{"backup", "core", "extensions", "monitoring"}

// groupVersionPatterns match the v1alpha1 group-versions of the OpenEverest
// API groups, as an apiVersion (core.openeverest.io/v1alpha1) or in a
// fully-qualified resource (instances.v1alpha1.core.openeverest.io), but not
// those of other groups below openeverest.io, such as duckdb.openeverest.io.
var groupVersionPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{
		regexp.MustCompile(`(^|[^A-Za-z0-9.-])(` + strings.Join(servedGroups, "|") + `)\.openeverest\.io/v1alpha1\b`),
		"${1}${2}.openeverest.io/v1",
	},
	{
		regexp.MustCompile(`\.v1alpha1\.(` + strings.Join(servedGroups, "|") + `)\.openeverest\.io\b`),
		".v1.${1}.openeverest.io",
	},
}

// rewriteGroupVersions rewrites the v1alpha1 group-versions of the
// OpenEverest API groups in s to v1.
func rewriteGroupVersions(s string) string {
	for _, p := range groupVersionPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// groupVersionLiterals rewrites the string literals and comments of the file
// that name a v1alpha1 group-version of an OpenEverest API group, such as an
// apiVersion in a test fixture, or the path of a field the v1 API renamed.
func (m *fileMigrator) groupVersionLiterals() {
	ast.Inspect(m.f, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			m.fieldPathArgs(call)
			return true
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if v := rewriteGroupVersions(lit.Value); v != lit.Value {
			if _, err := strconv.Unquote(v); err == nil {
				lit.Value = v
				m.note("names the v1 API versions")
			}
		}
		if v := rewriteFieldPaths(lit.Value); v != lit.Value {
			if _, err := strconv.Unquote(v); err == nil {
				lit.Value = v
				m.note("names the fields of the component service the v1 API renamed")
			}
		}
		return true
	})
	for _, group := range m.f.Comments {
		for _, c := range group.List {
			v := rewriteGroupVersions(c.Text)
			v = apiDirPattern.ReplaceAllString(v, "${1}/v1")
			if v != c.Text {
				c.Text = v
				m.note("names the v1 API versions")
			}
		}
	}
}

// apiDirPattern matches the directory of a v1alpha1 API package of the
// OpenEverest repository, as a comment names it.
var apiDirPattern = regexp.MustCompile(`\b(api/(?:v2/)?(?:` + strings.Join(apiGroups, "|") + `))/v1alpha1\b`)
