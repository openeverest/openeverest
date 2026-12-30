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
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// textExtensions are the files other than Go sources whose OpenEverest
// group-versions the migration rewrites: manifests, charts, tests, scripts,
// build files and docs.
var textExtensions = []string{
	"", ".mk", ".sh", ".bash", ".yaml", ".yml", ".json", ".toml", ".tpl", ".txt",
	".md", ".mdx", ".star", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsonnet", ".cue",
}

// textFile is the outcome of migrating a file other than a Go source.
type textFile struct {
	out        []byte
	changed    bool
	notes      []string
	references []Problem
	// apiChanges are fields the v1 API changed that the migration could
	// not rewrite, which the API server rejects.
	apiChanges []Problem
}

func (t *textFile) note(s string) {
	t.changed = true
	if !slices.Contains(t.notes, s) {
		t.notes = append(t.notes, s)
	}
}

// listTextFiles returns the files of the module in dir, other than Go
// sources, whose references to OpenEverest the migration rewrites. It skips
// what findReferences skips, the directories of nested modules, which are
// migrated on their own, and changelogs, which record history.
func listTextFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if name == "vendor" || name == "bin" || name == ".git" || name == "node_modules" ||
				(strings.HasPrefix(name, ".") && name != ".github") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || name == "go.mod" || name == "go.sum" || name == ConfigFile ||
			strings.HasPrefix(strings.ToUpper(name), "CHANGELOG") ||
			!slices.Contains(textExtensions, filepath.Ext(name)) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing the files of %s: %w", dir, err)
	}
	return files, nil
}

// migrateTextFile migrates the file rel, other than a Go source, with
// content data.
func migrateTextFile(rel string, data []byte) *textFile {
	res := &textFile{}
	if bytes.IndexByte(data, 0) >= 0 {
		return res
	}
	src := string(data)
	out := src
	switch {
	case isGolangciConfig(rel):
		out = rewriteGciPrefix(out)
		if out != src {
			res.note("formats the imports of " + repo + " as one group")
		}
	case isBuildFile(rel):
		if o := rewriteBuildLines(out); o != out {
			out = o
			res.note("reads the CRDs and the OpenEverest version from " + APIModule)
		}
	}
	if o := rewriteGroupVersions(out); o != out {
		out = o
		res.note("names the v1 API versions")
	}
	if o := rewriteFieldPaths(out); o != out {
		out = o
		res.note("names the fields of the component service the v1 API renamed")
	}
	if ext := filepath.Ext(rel); ext == ".yaml" || ext == ".yml" {
		lines, notes, fixes := renameYAMLFields(strings.Split(out, "\n"))
		out = strings.Join(lines, "\n")
		for _, n := range notes {
			res.note(n)
		}
		for _, r := range fixes {
			r.Pos = fmt.Sprintf("%s:%s", rel, r.Pos)
			res.apiChanges = append(res.apiChanges, r)
		}
	}
	if out != src {
		res.out, res.changed = []byte(out), true
	} else {
		res.changed = false
	}
	return res
}

// isGolangciConfig reports whether rel is a golangci-lint configuration.
func isGolangciConfig(rel string) bool {
	base := filepath.Base(rel)
	return base == ".golangci.yml" || base == ".golangci.yaml" || base == ".golangci.toml" || base == ".golangci.json"
}

// isBuildFile reports whether rel is a Makefile, a script or a CI workflow,
// whose lines that read the CRDs or the version of core the migration
// rewrites.
func isBuildFile(rel string) bool {
	base := filepath.Base(rel)
	ext := filepath.Ext(rel)
	switch {
	case base == "Makefile" || base == "GNUmakefile" || base == "makefile" || base == "Tiltfile" || ext == ".mk":
		return true
	case ext == ".sh" || ext == ".bash":
		return true
	case strings.HasPrefix(rel, ".github/workflows/") || strings.HasPrefix(rel, ".github/actions/"):
		return ext == ".yaml" || ext == ".yml"
	}
	return false
}

// oldModuleToken matches the path of the old core module as a module, not as
// the prefix of a package path.
var oldModuleToken = regexp.MustCompile(regexp.QuoteMeta(OldCoreModule) + `([^/A-Za-z0-9_.-]|$)`)

// rewriteGciPrefix makes the gci sections, and goimports' local prefixes,
// that name the old core module name the OpenEverest repository, the prefix
// of every module it publishes.
func rewriteGciPrefix(s string) string {
	return oldModuleToken.ReplaceAllString(s, repo+"${1}")
}

// rewriteBuildLines rewrites the lines of a build file that read the CRDs from
// the directory of the old core module, or its version from go.mod, to read
// them from the api module: the CRDs are in its directory crds, and it is
// released with every core at the same version.
func rewriteBuildLines(s string) string {
	if !oldModuleToken.MatchString(s) {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.Contains(line, "go list -m") && strings.Contains(line, "/"+oldCRDsName) {
			lines[i] = strings.ReplaceAll(line, "/config/crd/"+oldCRDsName, "/crds")
		}
		lines[i] = oldModuleToken.ReplaceAllString(lines[i], APIModule+"${1}")
	}
	return strings.Join(lines, "\n")
}

// fieldPaths match the paths of the Instance fields the v1 API renamed, as
// the UI schema of a topology and the conformance tests name them.
var fieldPaths = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(components(?:\.[^.\s\[]+|\[[^\]\s]+\])\.service\.)loadBalancerService\.sourceRanges\b`), "${1}loadBalancerSourceRanges"},
	{regexp.MustCompile(`(components(?:\.[^.\s\[]+|\[[^\]\s]+\])\.service\.)serviceType\b`), "${1}type"},
}

// rewriteFieldPaths rewrites the paths of the fields the v1 API renamed.
func rewriteFieldPaths(s string) string {
	for _, p := range fieldPaths {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

// yamlKey matches a line of a YAML mapping: its indentation, the dashes of
// the sequences it opens, the key and the rest of the line.
var yamlKey = regexp.MustCompile(`^(\s*)((?:-\s+)*)([A-Za-z_][A-Za-z0-9_.-]*):(\s.*|)$`)

// yamlFrame is a key of the path to a line of a YAML document.
type yamlFrame struct {
	indent int
	key    string
}

// yamlObject is a mapping of a YAML document that names an apiVersion, and
// the OpenEverest API group of that apiVersion, if any.
type yamlObject struct {
	indent int
	group  string
}

var apiVersionValue = regexp.MustCompile(`^["']?([a-z]+)\.openeverest\.io/v1["']?\s*(#.*)?$`)

// renameYAMLFields renames, in the objects of the OpenEverest API groups the
// YAML lines hold, the fields the v1 API renamed, and returns the lines and
// what it could not rename, with the line numbers.
//
// It reads the lines, not a YAML tree, so that it keeps comments, layout and
// Helm template directives, and so it only renames a field written as a
// key on a line of its own, with a literal value where the value changed.
func renameYAMLFields(lines []string) ([]string, []string, []Problem) {
	var (
		out     []string
		notes   []string
		fixes   []Problem
		path    []yamlFrame
		objects []yamlObject
	)
	note := func(s string) {
		if !slices.Contains(notes, s) {
			notes = append(notes, s)
		}
	}
	fix := func(i int, format string, args ...any) {
		fixes = append(fixes, Problem{Pos: fmt.Sprint(i + 1), Message: fmt.Sprintf(format, args...)})
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "---") {
			path, objects = nil, nil
			out = append(out, line)
			continue
		}
		m := yamlKey.FindStringSubmatch(line)
		if m == nil {
			out = append(out, line)
			continue
		}
		indent := len(m[1]) + len(m[2])
		key, rest := m[3], m[4]
		for len(path) > 0 && path[len(path)-1].indent >= indent {
			path = path[:len(path)-1]
		}
		for len(objects) > 0 && objects[len(objects)-1].indent > indent {
			objects = objects[:len(objects)-1]
		}
		parent := ""
		if len(path) > 0 {
			parent = path[len(path)-1].key
		}
		path = append(path, yamlFrame{indent, key})
		if key == "apiVersion" {
			if len(objects) > 0 && objects[len(objects)-1].indent == indent {
				objects = objects[:len(objects)-1]
			}
			group := ""
			if v := apiVersionValue.FindStringSubmatch(strings.TrimSpace(rest)); v != nil && slices.Contains(servedGroups, v[1]) {
				group = v[1]
			}
			objects = append(objects, yamlObject{indent, group})
		}
		group := ""
		if len(objects) > 0 {
			group = objects[len(objects)-1].group
		} else if slices.ContainsFunc(path, func(f yamlFrame) bool { return f.key == "components" }) {
			// An Instance spec without its object, such as a preset in
			// the values of a chart: the shape of components is core's.
			group = "core"
		}
		value, literal := yamlScalar(rest)
		lead := m[1] + m[2]
		renamed := func(to, val string) {
			out = append(out, lead+to+":"+val)
			note(fmt.Sprintf("renames %s to %s, as the v1 API does", key, to))
		}
		// recased writes an enum value the v1 API recased, and reports a
		// value it can't check.
		recased := func(what string, old, valid []string) bool {
			switch {
			case slices.Contains(old, value):
				out = append(out, lead+key+": "+strings.ToUpper(value[:1])+value[1:]+yamlComment(rest))
				note(fmt.Sprintf("writes %s in PascalCase, as the v1 API does", key))
				return true
			case !slices.Contains(valid, value):
				fix(i, "%s is one of %s in the v1 API", what, strings.Join(valid, ", "))
			}
			return false
		}
		under := func(k string) bool { return slices.ContainsFunc(path, func(f yamlFrame) bool { return f.key == k }) }
		if under("properties") || under("openAPIV3Schema") {
			// A JSON schema, such as the parameters of a Provider, whose
			// properties may be named as the fields are.
			out = append(out, line)
			continue
		}
		inComponentTypes := under("componentTypes")
		switch {
		case group == "core" && parent == "service" && key == "serviceType":
			renamed("type", rest)
			if literal && !slices.Contains(serviceTypes, value) {
				fix(i, "the service type is one of %s in the v1 API", strings.Join(serviceTypes, ", "))
			}
			continue
		case group == "core" && parent == "service" && key == "type" && literal && !slices.Contains(serviceTypes, value):
			fix(i, "the service type is one of %s in the v1 API", strings.Join(serviceTypes, ", "))
		case group == "core" && parent == "service" && key == "loadBalancerService" && (value == "null" || value == "~"):
			// A merge patch that clears it.
			renamed("loadBalancerSourceRanges", rest)
			continue
		case group == "core" && parent == "service" && key == "loadBalancerService":
			if folded, ok := foldSourceRanges(lines, i, indent, lead); ok {
				out = append(out, folded)
				note("renames loadBalancerService.sourceRanges to loadBalancerSourceRanges, as the v1 API does")
				i++
				continue
			}
			fix(i, "loadBalancerService is removed in the v1 API: its sourceRanges are loadBalancerSourceRanges of the service")
		case group == "core" && parent == "retention" && key == "type":
			if recased("a retention type", []string{"count", "time"}, []string{"Count", "Time"}) {
				continue
			}
		case (group == "core" || group == "backup") && key == "recoveryTarget":
			// A Restore's, and an Instance's dataSource.
			if recased("recoveryTarget", []string{"date", "latest"}, []string{"Date", "Latest"}) {
				continue
			}
		case group == "core" && parent == "tls" && key == "required" && under("connections"):
			// The connections of an Instance's monitoring status.
			if v, ok := map[string]string{"true": "Required", "false": "Optional"}[value]; ok {
				renamed("mode", " "+v+yamlComment(rest))
				continue
			}
			fix(i, "tls.required is tls.mode in the v1 API, Required or Optional")
		case inComponentTypes && (group == "core" || group == "") && parent == "versions" && key == "deprecated":
			// A Provider's version catalog, and provider-sdk's
			// definition/versions.yaml, which becomes it.
			switch {
			case value == "true":
				renamed("stage", " Deprecated"+yamlComment(rest))
				continue
			case value == "false" && m[2] == "":
				note("drops deprecated: false, as stage is Supported when omitted in the v1 API")
				continue
			case value == "false":
				renamed("stage", " Supported"+yamlComment(rest))
				continue
			}
			fix(i, "deprecated is stage in the v1 API: Deprecated, or Supported when omitted")
		case group == "backup" && parent == "status" && key == "lastObservedGeneration":
			renamed("observedGeneration", rest)
			continue
		case group == "backup" && parent == "status" && key == "size" && literal && !quantity.MatchString(value):
			fix(i, "a Backup's status.size is a quantity of bytes in the v1 API, such as 1536Mi")
		case group == "backup" && parent == "spec" && key == "supportsImport",
			group == "backup" && parent == "providerManaged" && key == "supportsPITR":
			to := map[string]string{"supportsImport": "backupImport", "supportsPITR": "pitr"}[key]
			if v, ok := map[string]string{"true": "Supported", "false": "None"}[value]; ok {
				renamed(to, " "+v+yamlComment(rest))
				continue
			}
			fix(i, "%s is %s in the v1 API, Supported or None", key, to)
		case group == "backup" && parent == "spec" && key == "instanceConstraints":
			fix(i, "BackupClass spec.instanceConstraints is removed in the v1 API: refuse an Instance the class can't back up in the provider's Validate")
		case group == "monitoring" && parent == "requires" && (key == "metrics" || key == "connection" || key == "logs"):
			// A MonitoringClass's requirements: a requirement is an object,
			// present when it holds.
			switch {
			case value == "true":
				out = append(out, lead+key+": {}"+yamlComment(rest))
				note("writes the requirements of a MonitoringClass as objects, as the v1 API does")
				continue
			case value == "false":
				note("writes the requirements of a MonitoringClass as objects, as the v1 API does")
				continue
			case value == "" || strings.HasPrefix(value, "{") && !strings.HasPrefix(value, "{{"):
				// An object already, on this line or the next ones.
			default:
				fix(i, "requires.%s is an object in the v1 API, set ({}) when the requirement holds and omitted otherwise", key)
			}
		case group == "extensions" && parent == "spec" && key == "enabled":
			if v, ok := map[string]string{"true": "Enabled", "false": "Disabled"}[value]; ok {
				renamed("state", " "+v+yamlComment(rest))
				continue
			}
			fix(i, "Plugin spec.enabled is spec.state in the v1 API, Enabled or Disabled")
		case group == "extensions" && parent == "spec" && key == "cli":
			fix(i, "Plugin spec.cli is removed in the v1 API")
		case group == "extensions" && parent == "backend" && key == "credentialsSecretRef":
			fix(i, "Plugin spec.backend.credentialsSecretRef is removed in the v1 API")
		case group == "extensions" && parent == "extensionPoints" && key == "type" && literal && !slices.Contains(extensionPointTypes, value):
			fix(i, "an extension point's type is one of %s in the v1 API", strings.Join(extensionPointTypes, ", "))
		case key == "kind" && group != "" && literal && objects[len(objects)-1].indent == indent && !slices.Contains(servedKinds[group], strings.TrimSuffix(value, "List")):
			fix(i, "%s.openeverest.io/v1 has no kind %s: its kinds are %s", group, value, strings.Join(servedKinds[group], ", "))
		}
		out = append(out, line)
	}
	return out, notes, fixes
}

// servedKinds are the kinds of each OpenEverest API group in the v1 API,
// which has no InstalledExtension.
var servedKinds = map[string][]string{
	"backup":     {"Backup", "BackupClass", "BackupImport", "BackupStorage", "BackupStorageClass", "Restore"},
	"core":       {"ClusterInstancePreset", "Instance", "InstancePreset", "Provider"},
	"extensions": {"Plugin"},
	"monitoring": {"MonitoringBinding", "MonitoringClass", "MonitoringDestination"},
}

// serviceTypes are the types of a component service in the v1 API, which
// has no ExternalName.
var serviceTypes = []string{"ClusterIP", "NodePort", "LoadBalancer"}

// extensionPointTypes are the types of a Plugin's extension points, which
// the v1 API made an enum.
var extensionPointTypes = []string{
	"route", "sidebarItem", "clusterDetailTab", "clusterAction", "clusterCard", "globalDashboardWidget",
	"settingsPanel", "instanceCreateFormSection", "instanceEditFormSection", "providerCatalog",
}

// quantity matches a resource quantity, as the v1 API validates
// BackupStatus.Size.
var quantity = regexp.MustCompile(`^(\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\+|-)?(([0-9]+(\.[0-9]*)?)|(\.[0-9]+))))?$`)

// yamlScalar returns the value of a YAML key line, without its comment and
// quotes, and whether it is a literal scalar the migration can read: not a
// Helm template directive, a mapping, a sequence or an anchor.
func yamlScalar(rest string) (string, bool) {
	v := strings.TrimSpace(rest)
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	} else if strings.HasPrefix(v, "#") {
		v = ""
	}
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		v = v[1 : len(v)-1]
	}
	literal := v != "" && !strings.Contains(v, "{{") && !strings.ContainsAny(v[:1], "{[&*!|>")
	return v, literal
}

// yamlComment returns the comment that ends a YAML key line, with the
// space before it, or "".
func yamlComment(rest string) string {
	if i := strings.Index(rest, " #"); i >= 0 {
		return rest[i:]
	}
	return ""
}

// foldSourceRanges folds a loadBalancerService mapping at line i, at
// indent, whose only key is sourceRanges on the next line, into the key
// loadBalancerSourceRanges, and returns the line that replaces both.
func foldSourceRanges(lines []string, i, indent int, lead string) (string, bool) {
	if m := yamlKey.FindStringSubmatch(lines[i]); m == nil || strings.TrimSpace(m[4]) != "" || i+1 >= len(lines) {
		return "", false
	}
	c := yamlKey.FindStringSubmatch(lines[i+1])
	if c == nil || c[2] != "" || c[3] != "sourceRanges" || len(c[1]) <= indent {
		return "", false
	}
	childIndent := len(c[1])
	for j := i + 2; j < len(lines); j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		li := len(lines[j]) - len(strings.TrimLeft(lines[j], " "))
		switch {
		case li <= indent:
			return lead + "loadBalancerSourceRanges:" + c[4], true
		case li < childIndent, li == childIndent && !strings.HasPrefix(t, "-"):
			// Another key of loadBalancerService.
			return "", false
		}
	}
	return lead + "loadBalancerSourceRanges:" + c[4], true
}
