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
		lines, notes, refs := renameYAMLFields(strings.Split(out, "\n"))
		out = strings.Join(lines, "\n")
		for _, n := range notes {
			res.note(n)
		}
		for _, r := range refs {
			r.Pos = fmt.Sprintf("%s:%s", rel, r.Pos)
			res.references = append(res.references, r)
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
		refs    []Problem
		path    []yamlFrame
		objects []yamlObject
	)
	note := func(s string) {
		if !slices.Contains(notes, s) {
			notes = append(notes, s)
		}
	}
	ref := func(i int, format string, args ...any) {
		refs = append(refs, Problem{Pos: fmt.Sprint(i + 1), Message: fmt.Sprintf(format, args...)})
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
		value := strings.TrimSpace(rest)
		lead := m[1] + m[2]
		renamed := func(to, val string) {
			out = append(out, lead+to+":"+val)
			note(fmt.Sprintf("renames %s to %s, as the v1 API does", key, to))
		}
		switch {
		case group == "core" && parent == "service" && key == "serviceType":
			renamed("type", rest)
			continue
		case group == "core" && parent == "service" && key == "loadBalancerService":
			if folded, ok := foldSourceRanges(lines, i, indent, lead); ok {
				out = append(out, folded)
				note("renames loadBalancerService.sourceRanges to loadBalancerSourceRanges, as the v1 API does")
				i++
				continue
			}
			ref(i, "loadBalancerService is removed in the v1 API: its sourceRanges are loadBalancerSourceRanges of the service")
		case group == "core" && parent == "retention" && key == "type" && (value == "count" || value == "time"),
			group == "core" && key == "recoveryTarget" && (value == "date" || value == "latest"):
			out = append(out, lead+key+": "+strings.ToUpper(value[:1])+value[1:])
			note(fmt.Sprintf("writes %s in PascalCase, as the v1 API does", key))
			continue
		case group == "backup" && parent == "status" && key == "lastObservedGeneration":
			renamed("observedGeneration", rest)
			continue
		case group == "backup" && parent == "spec" && key == "supportsImport",
			group == "backup" && parent == "providerManaged" && key == "supportsPITR":
			to := map[string]string{"supportsImport": "backupImport", "supportsPITR": "pitr"}[key]
			if v, ok := map[string]string{"true": "Supported", "false": "None"}[value]; ok {
				renamed(to, " "+v)
				continue
			}
			ref(i, "%s is %s in the v1 API, Supported or None", key, to)
		case group == "backup" && parent == "spec" && key == "instanceConstraints":
			ref(i, "BackupClass spec.instanceConstraints is removed in the v1 API: refuse an Instance the class can't back up in the provider's Validate")
		case group == "extensions" && parent == "spec" && key == "enabled":
			if v, ok := map[string]string{"true": "Enabled", "false": "Disabled"}[value]; ok {
				renamed("state", " "+v)
				continue
			}
			ref(i, "Plugin spec.enabled is spec.state in the v1 API, Enabled or Disabled")
		}
		out = append(out, line)
	}
	return out, notes, refs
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
