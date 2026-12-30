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

// Command gen-chart writes the files of the openeverest Helm chart that come
// from config/: the CRDs, the controller's RBAC and the built-in
// BackupStorageClasses. `make generate-chart` builds each of those
// kustomizations into a directory, one file per object, and hands the
// directories to this command, which turns them into chart templates:
//
//   - each CRD goes to the templates of the openeverest-crds chart, next to
//     the openeverest chart, under the name kustomize gave it, with the labels the chart's upgrade checks look for
//     (openeverest.io/crd and openeverest.io/version, set to the
//     openeverest-crds chart's appVersion) and helm.sh/resource-policy: keep,
//     so that neither helm uninstall nor a release that stops rendering a CRD
//     deletes it, and every object of its kind with it. crds/ links to every
//     one of them.
//   - the controller's ServiceAccount, Roles and bindings go to
//     templates/openeverest-controller, renamed openeverest-controller[-*], in
//     the release namespace and behind controller.enabled.
//   - each BackupStorageClass goes to templates/backupstorageclasses.
//
// Files a previous run wrote for an object that is gone are removed.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	crdLabel     = "openeverest.io/crd"
	versionLabel = "openeverest.io/version"
	strTag       = "!!str"

	// resourcePolicyAnnotation set to keepPolicy makes Helm leave an object
	// in place when it would delete it.
	resourcePolicyAnnotation = "helm.sh/resource-policy"
	keepPolicy               = "keep"
)

func main() {
	chart := flag.String("chart", "charts/openeverest", "the openeverest chart directory")
	crds := flag.String("crds", "", "the output of kustomize build config/crd --output DIR")
	rbac := flag.String("rbac", "", "the output of kustomize build config/rbac --output DIR")
	classes := flag.String("backupstorageclasses", "", "the output of kustomize build config/backupstorageclasses --output DIR")
	flag.Parse()
	if *crds == "" || *rbac == "" || *classes == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*chart, *crds, *rbac, *classes); err != nil {
		fmt.Fprintln(os.Stderr, "gen-chart:", err)
		os.Exit(1)
	}
}

func run(chart, crds, rbac, classes string) error {
	if err := writeCRDs(chart, crds); err != nil {
		return fmt.Errorf("CRDs: %w", err)
	}
	if err := writeControllerRBAC(chart, rbac); err != nil {
		return fmt.Errorf("controller RBAC: %w", err)
	}
	if err := writeBackupStorageClasses(chart, classes); err != nil {
		return fmt.Errorf("BackupStorageClasses: %w", err)
	}
	return nil
}

// crdsChart is the openeverest-crds chart, relative to the openeverest chart:
// its sibling, which the openeverest chart doesn't list as a dependency. Helm
// loads every chart in a chart's charts/ directory, listed or not.
const crdsChart = "../openeverest-crds"

// writeCRDs replaces the CRD templates of the openeverest-crds chart with the
// CRDs in src, and the links in crds/ with links to them.
func writeCRDs(chart, src string) error {
	version, err := appVersion(filepath.Join(chart, crdsChart, "Chart.yaml"))
	if err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(src, "*.yaml"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no CRDs in %s", src)
	}
	templates := filepath.Join(chart, crdsChart, "templates")
	links := filepath.Join(chart, "crds")
	written := make(map[string]bool, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // kustomize's output
		if err != nil {
			return err
		}
		out, err := setMetadata(data,
			map[string]string{crdLabel: "true", versionLabel: version},
			map[string]string{resourcePolicyAnnotation: keepPolicy},
		)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(file), err)
		}
		name := filepath.Base(file)
		written[name] = true
		if err := writeFile(filepath.Join(templates, name), out); err != nil {
			return err
		}
		if err := writeLink(filepath.Join(links, name), filepath.Join("..", crdsChart, "templates", name)); err != nil {
			return err
		}
	}
	// .tpl templates are no CRDs, and crds/ holds nothing but the links.
	if err := removeStale(templates, written, func(e fs.DirEntry) bool { return e.Type().IsRegular() }); err != nil {
		return err
	}
	return removeStale(links, written, func(e fs.DirEntry) bool { return e.Type()&fs.ModeSymlink != 0 })
}

// removeStale removes the YAML files in dir that match and that this run
// didn't write: those of objects config/ no longer has.
func removeStale(dir string, written map[string]bool, match func(fs.DirEntry) bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".yaml") && match(e) && !written[e.Name()] {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// appVersion returns the appVersion of the Chart.yaml at path.
func appVersion(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a file of the chart
	if err != nil {
		return "", err
	}
	var chart struct {
		AppVersion string `yaml:"appVersion"`
	}
	if err := yaml.Unmarshal(data, &chart); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if chart.AppVersion == "" {
		return "", fmt.Errorf("%s has no appVersion", path)
	}
	return chart.AppVersion, nil
}

// setMetadata adds labels and annotations to the metadata of the object in
// data, and renders it with sequences indented under their key, as the
// chart's CRDs always were.
func setMetadata(data []byte, labels, annotations map[string]string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, errors.New("not a single YAML document")
	}
	metadata := mapping(doc.Content[0], "metadata")
	if metadata == nil {
		return nil, errors.New("no metadata")
	}
	setMapping(metadata, "annotations", annotations)
	setMapping(metadata, "labels", labels)
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// setMapping sets each of values in the mapping under key in the mapping
// node m, which it adds after m's other keys when m has none: a value
// already there is replaced, the others are added in key order.
func setMapping(m *yaml.Node, key string, values map[string]string) {
	node := mapping(m, key)
	if node == nil {
		node = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: strTag, Value: key}, node)
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		value := &yaml.Node{Kind: yaml.ScalarNode, Tag: strTag, Value: values[k]}
		if v := scalar(node, k); v != nil {
			*v = *value
			continue
		}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: strTag, Value: k}, value)
	}
}

// mapping returns the mapping under key in the mapping node m, or nil.
func mapping(m *yaml.Node, key string) *yaml.Node {
	if v := scalar(m, key); v != nil && v.Kind == yaml.MappingNode {
		return v
	}
	return nil
}

// scalar returns the value under key in the mapping node m, or nil.
func scalar(m *yaml.Node, key string) *yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// controllerTemplate is a template of the controller, and the kustomize
// output file of config/rbac it comes from, by the suffix of its name.
type controllerTemplate struct{ suffix, template string }

// controllerTemplates returns the files of config/rbac that the chart
// ships. The rest of config/rbac (the metrics roles, the admin, editor and
// viewer roles of each kind, and the built-in manifests role, which only a
// controller that applies the built-in manifests needs: the chart renders
// them and passes --apply-builtin-manifests=false) isn't part of the
// chart, and leaderelection.rolebinding.yaml is written by hand.
func controllerTemplates() []controllerTemplate {
	return []controllerTemplate{
		{"_clusterrole_manager-role.yaml", "clusterrole.yaml"},
		{"_clusterrolebinding_manager-rolebinding.yaml", "clusterrolebinding.yaml"},
		{"_role_bootstrap-role.yaml", "bootstrap.role.yaml"},
		{"_rolebinding_bootstrap-rolebinding.yaml", "bootstrap.rolebinding.yaml"},
		{"_role_leader-election-role.yaml", "leaderelection.role.yaml"},
		{"_serviceaccount_controller-manager.yaml", "serviceaccount.yaml"},
	}
}

// renames returns the replacements made on every line of an RBAC manifest,
// in order: each replaces the first match on the line, and an old string
// that ends in "$" matches only at the end of the line. config/rbac names
// its objects for kustomize's namePrefix in config/default; the chart gives
// them the fixed names openeverest-controller[-<purpose>], a role and its
// binding alike, and puts them in the release namespace.
func renames() []struct{ old, new string } {
	const controller = "name: openeverest-controller"
	return []struct{ old, new string }{
		{"name: manager-role$", controller},
		{"name: manager-rolebinding$", controller},
		{"name: controller-manager$", controller},
		{"name: leader-election-role$", "name: openeverest-controller-leader-election"},
		{"name: leader-election-role-binding$", "name: openeverest-controller-leader-election"},
		{"name: bootstrap-role$", "name: openeverest-controller-bootstrap"},
		{"name: bootstrap-rolebinding$", "name: openeverest-controller-bootstrap"},
		{"name: builtin-manifests-role$", "name: openeverest-controller-builtin-manifests"},
		{"name: builtin-manifests-rolebinding$", "name: openeverest-controller-builtin-manifests"},
		{"name: metrics-auth-role$", "name: openeverest-controller-metrics-auth"},
		{"name: metrics-auth-rolebinding$", "name: openeverest-controller-metrics-auth"},
		{"name: metrics-reader$", "name: openeverest-metrics-reader"},
		{"namespace: system", "namespace: {{ .Release.Namespace }}"},
	}
}

// generatedHeader starts every template this command writes.
func generatedHeader(src string) string {
	return "# This file is auto-generated from the openeverest repo's " + src + " via kustomize.\n" +
		"# Do not edit manually. Run: make generate-chart\n"
}

// writeControllerRBAC writes the templates of controllerTemplates from the
// RBAC manifests in src.
func writeControllerRBAC(chart, src string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	dir := filepath.Join(chart, "templates", "openeverest-controller")
	for _, t := range controllerTemplates() {
		var file string
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), t.suffix) {
				file = filepath.Join(src, e.Name())
				break
			}
		}
		if file == "" {
			return fmt.Errorf("no *%s in the output of config/rbac, for %s", t.suffix, t.template)
		}
		data, err := os.ReadFile(file) //nolint:gosec // kustomize's output
		if err != nil {
			return err
		}
		var out strings.Builder
		out.WriteString("{{- if .Values.controller.enabled }}\n")
		out.WriteString(generatedHeader("config/rbac/"))
		for line := range strings.Lines(withChartLabels(inReleaseNamespace(string(data)))) {
			out.WriteString(renameLine(line))
		}
		out.WriteString("{{- end }}\n")
		if err := writeFile(filepath.Join(dir, t.template), []byte(out.String())); err != nil {
			return err
		}
	}
	return nil
}

// inReleaseNamespace returns the manifest of one object, data, with
// metadata.namespace set to the "system" that renames puts the release
// namespace in, when it is a namespaced object without one: config/
// default's kustomization sets it, config/rbac's doesn't, and an object
// without one lands in the namespace of whoever applies the chart's output.
func inReleaseNamespace(data string) string {
	var kind string
	for line := range strings.Lines(data) {
		if k, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "kind: "); ok {
			kind = k
			break
		}
	}
	// The kinds of config/rbac's objects that live in a namespace.
	if !slices.Contains([]string{"Role", "RoleBinding", "ServiceAccount"}, kind) {
		return data
	}
	for line := range strings.Lines(data) {
		if strings.HasPrefix(line, "  namespace: ") {
			return data
		}
	}
	before, after, ok := cutMetadata(data)
	if !ok {
		return data
	}
	return before + "metadata:\n  namespace: system\n" + after
}

// chartLabels are the labels of every object generated from config/, the
// chart's own (openeverest.labels in _helpers.tpl), of the controller.
const chartLabels = "  labels:\n    {{- include \"openeverest.labels\" (list $ \"controller\") | nindent 4 }}\n"

// withChartLabels returns the manifest of one object, data, with
// chartLabels in place of the labels config/ gives it, such as
// app.kubernetes.io/managed-by: kustomize, which Helm's objects shouldn't
// carry.
func withChartLabels(data string) string {
	before, after, ok := cutMetadata(data)
	if !ok {
		return data
	}
	var meta strings.Builder
	inLabels := false
	rest := after
	for line := range strings.Lines(after) {
		if !strings.HasPrefix(line, "  ") {
			break // the end of metadata
		}
		rest = rest[len(line):]
		switch {
		case line == "  labels:\n":
			inLabels = true
			continue
		case inLabels && strings.HasPrefix(line, "    "):
			continue
		}
		inLabels = false
		meta.WriteString(line)
	}
	return before + "metadata:\n" + chartLabels + meta.String() + rest
}

// cutMetadata cuts the manifest of one object, data, around its top-level
// "metadata:" line, like strings.Cut: the text before it keeps the newline
// ending the line before.
func cutMetadata(data string) (string, string, bool) {
	before, after, ok := strings.Cut("\n"+data, "\nmetadata:\n")
	if !ok {
		return data, "", false
	}
	if before != "" {
		before = before[1:] + "\n"
	}
	return before, after, true
}

// renameLine applies rename to line, which may end in a newline.
func renameLine(line string) string {
	text, nl := strings.CutSuffix(line, "\n")
	for _, r := range renames() {
		if old, ok := strings.CutSuffix(r.old, "$"); ok {
			if strings.HasSuffix(text, old) {
				text = text[:len(text)-len(old)] + r.new
			}
			continue
		}
		text = strings.Replace(text, r.old, r.new, 1)
	}
	if nl {
		text += "\n"
	}
	return text
}

// writeBackupStorageClasses replaces the BackupStorageClass templates with
// the classes in src, one template per class, named after it.
func writeBackupStorageClasses(chart, src string) error {
	files, err := filepath.Glob(filepath.Join(src, "*_backupstorageclass_*.yaml"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no BackupStorageClasses in %s", src)
	}
	dir := filepath.Join(chart, "templates", "backupstorageclasses")
	written := make(map[string]bool, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // kustomize's output
		if err != nil {
			return err
		}
		_, name, _ := strings.Cut(filepath.Base(file), "_backupstorageclass_")
		written[name] = true
		out := []byte(generatedHeader("config/backupstorageclasses/") + withChartLabels(string(data)))
		if err := writeFile(filepath.Join(dir, name), out); err != nil {
			return err
		}
	}
	return removeStale(dir, written, func(fs.DirEntry) bool { return true })
}

// writeFile writes data to path, unless path holds it already: Tilt reloads
// the chart on every write.
func writeFile(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) { //nolint:gosec // a file of the chart
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // a directory of the chart
		return err
	}
	return os.WriteFile(path, data, 0o644) //nolint:gosec // a file of the chart, read by Helm
}

// writeLink makes path a symbolic link to target, unless it is one already.
func writeLink(path, target string) error {
	if old, err := os.Readlink(path); err == nil && old == target {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // a directory of the chart
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(target, path)
}
