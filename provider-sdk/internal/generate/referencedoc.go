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

package generate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8syaml "sigs.k8s.io/yaml"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// writeReferenceDoc renders the Provider named name with spec specMap, and
// its BackupClass manifests, into a Markdown reference at path. It fails if a
// field the provider defines has no description. Descriptions are the Go doc
// comments of the types under definition/, which the schemas carry.
func writeReferenceDoc(path, name string, specMap map[string]any, backupClassDocs [][]byte) error {
	data, err := yaml.Marshal(map[string]any{"metadata": map[string]any{"name": name}, "spec": specMap})
	if err != nil {
		return fmt.Errorf("marshaling provider: %w", err)
	}
	var provider oecorev1.Provider
	if err := k8syaml.Unmarshal(data, &provider); err != nil {
		return fmt.Errorf("reading provider: %w", err)
	}
	classes := make([]backupv1.BackupClass, len(backupClassDocs))
	for i, doc := range backupClassDocs {
		if err := k8syaml.Unmarshal(doc, &classes[i]); err != nil {
			return fmt.Errorf("reading backup class: %w", err)
		}
	}
	instanceSpec, err := loadCoreInstanceSpec()
	if err != nil {
		return err
	}
	doc, err := renderReferenceDoc(&provider, classes, instanceSpec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating reference doc directory: %w", err)
	}
	if err := os.WriteFile(path, doc, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	fmt.Fprintf(os.Stderr, "Generated: %s\n", path)
	return nil
}

// section is one schema users fill in, such as the fields of an Instance component.
type section struct {
	title  string
	where  string
	schema *apiextensionsv1.JSONSchemaProps
	// prefix is the path of the schema's fields, such as "spec.".
	prefix string
	// strict lists the paths whose fields the provider defines. Those must
	// have a description; the core API's fields are only reported.
	strict []string
}

// classSections are the values of Backups and Restores, defined by BackupClasses.
// The BackupClass values of an Instance's schedules and PITR are in its sections.
func classSections(classes []backupv1.BackupClass) []section {
	var out []section
	for _, class := range classes {
		out = append(out, section{
			title: fmt.Sprintf("BackupClass %s: backups", class.Name),
			where: "`spec.parameters` of a Backup, and `spec.backup.storages[].schedules[].parameters` of an Instance, " +
				fmt.Sprintf("with BackupClass `%s`", class.Name),
			schema: schemaOf(&class.Spec.ParametersSchema),
			strict: []string{""},
		}, section{
			title:  fmt.Sprintf("BackupClass %s: restores", class.Name),
			where:  fmt.Sprintf("`spec.parameters` of a Restore from a backup of BackupClass `%s`", class.Name),
			schema: schemaOf(&class.Spec.RestoreParametersSchema),
			strict: []string{""},
		})
		// With one class, its PITR values are in the Instance section.
		if pm := class.Spec.ProviderManaged; len(classes) > 1 && pm != nil {
			out = append(out, section{
				title:  fmt.Sprintf("BackupClass %s: point-in-time recovery", class.Name),
				where:  fmt.Sprintf("`spec.backup.storages[].pitr.parameters` of an Instance, with BackupClass `%s`", class.Name),
				schema: schemaOf(pm.PITRParametersSchema),
				strict: []string{""},
			})
		}
	}
	return slices.DeleteFunc(out, func(s section) bool { return len(s.schema.Properties) == 0 })
}

// dataSections are the values of the Secrets and ConfigMaps the provider
// defines.
func dataSections(spec oecorev1.ProviderSpec) []section {
	var out []section
	add := func(kind, name string, schema *common.ParametersSchema) {
		if hasFields(schema) {
			out = append(out, section{
				title:  fmt.Sprintf("%s %s", kind, name),
				where:  fmt.Sprintf("the data of a %s of the provider's `%s` definition", kind, name),
				schema: schema.OpenAPIV3Schema,
				strict: []string{""},
			})
		}
	}
	for _, name := range sortedKeys(spec.Secrets) {
		add("Secret", name, spec.Secrets[name].ParametersSchema)
	}
	for _, name := range sortedKeys(spec.ConfigMaps) {
		add("ConfigMap", name, spec.ConfigMaps[name].ParametersSchema)
	}
	return out
}

// schemaOf is the schema of a ParametersSchema, empty if it has none.
func schemaOf(p *common.ParametersSchema) *apiextensionsv1.JSONSchemaProps {
	if p == nil || p.OpenAPIV3Schema == nil {
		return &apiextensionsv1.JSONSchemaProps{}
	}
	return p.OpenAPIV3Schema
}

// isStrict tells whether path is below one of the strict paths.
func isStrict(path string, strict []string) bool {
	for _, p := range strict {
		if p == "" || path == p || strings.HasPrefix(path, p+".") || strings.HasPrefix(path, p+"[") {
			return true
		}
	}
	return false
}

func renderReferenceDoc(provider *oecorev1.Provider, classes []backupv1.BackupClass, instanceSpec *apiextensionsv1.JSONSchemaProps) ([]byte, error) {
	var b bytes.Buffer
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	secs := slices.Concat(instanceSections(provider, classes, instanceSpec), classSections(classes), dataSections(provider.Spec))

	w("<!-- Generated by `provider-sdk generate --reference-doc` from the OpenEverest Instance CRD and\n")
	w("     the doc comments of the types in definition/. Do not edit: change the comments and regenerate. -->\n\n")
	w("# %s reference\n\n", provider.Name)
	w("Every field of an Instance (`spec`) of this provider, with its type, constraints and\n")
	w("description, and the values the provider defines for other objects, such as Backups.\n")
	w("The fields every provider has are OpenEverest's (`kubectl explain instance.spec`); the\n")
	w("provider adds the versions, the topologies and components it supports, and the schemas of\n")
	w("the `parameters` fields. The provider's admission webhook checks `parameters` against those\n")
	w("schemas, which the `Provider`\n")
	w("and `BackupClass` resources publish (`kubectl get provider %s -o yaml`).\n\n", provider.Name)

	w("- [Versions](#versions)\n- [Topologies](#topologies)\n")
	for _, s := range secs {
		w("- [%s](#%s)\n", s.title, anchor(s.title))
	}
	w("\n")

	renderVersions(w, provider.Spec)
	renderTopologies(w, provider.Spec)

	var missing, core []string
	for _, s := range secs {
		w("## %s\n\n", s.title)
		w("Set in %s.\n\n", s.where)
		for _, path := range renderFields(w, s.prefix, s.schema, 0) {
			if isStrict(path, s.strict) {
				missing = append(missing, fmt.Sprintf("%s: %s", s.title, path))
			} else {
				core = append(core, path)
			}
		}
	}

	if len(core) > 0 {
		// Not this provider's to fix: report, so they reach OpenEverest.
		fmt.Fprintf(os.Stderr, "reference doc: %d fields of the OpenEverest API have no description:\n  %s\n",
			len(core), strings.Join(core, "\n  "))
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no description for %d fields; add a doc comment to their Go field:\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}
	return append(bytes.TrimRight(b.Bytes(), "\n"), '\n'), nil
}

func renderVersions(w func(string, ...any), spec oecorev1.ProviderSpec) {
	w("## Versions\n\n")
	w("`spec.version` of an Instance selects one of these releases (default `%s`).\n\n", spec.DefaultVersion)
	components := map[string]bool{}
	for _, v := range spec.Versions {
		for c := range v.Components {
			components[c] = true
		}
	}
	names := sortedKeys(components)
	w("| Version |")
	for _, c := range names {
		w(" %s |", c)
	}
	w("\n|---|")
	for range names {
		w("---|")
	}
	w("\n")
	for _, v := range spec.Versions {
		w("| `%s` |", v.Name)
		for _, c := range names {
			w(" %s |", componentVersion(spec, c, v.Components[c]))
		}
		w("\n")
	}
	w("\n")
}

// componentVersion shows a component's version with the image it runs.
func componentVersion(spec oecorev1.ProviderSpec, component, version string) string {
	if version == "" {
		return ""
	}
	if c, ok := spec.Components[component]; ok {
		for _, cv := range spec.ComponentTypes[c.Type].Versions {
			if cv.Version == version && cv.Image != "" {
				return fmt.Sprintf("%s (`%s`)", version, cv.Image)
			}
		}
	}
	return version
}

func renderTopologies(w func(string, ...any), spec oecorev1.ProviderSpec) {
	w("## Topologies\n\n")
	w("`spec.topology.type` of an Instance, and the components it has under `spec.components`.\n\n")
	w("| Topology | Component | Type | Optional |\n|---|---|---|---|\n")
	for _, name := range sortedKeys(spec.Topologies) {
		t := spec.Topologies[name]
		for _, c := range sortedKeys(t.Components) {
			typ := strings.Join(allowedComponentTypes(spec, c, t.Components[c]), ", ")
			optional := ""
			if t.Components[c].Optional {
				optional = "yes"
			}
			w("| `%s` | `%s` | %s | %s |\n", name, c, typ, optional)
		}
	}
	w("\n")
}

// renderFields writes a heading per property of s, depth first, and returns
// the paths of the properties without a description.
func renderFields(w func(string, ...any), prefix string, s *apiextensionsv1.JSONSchemaProps, depth int) []string {
	if s == nil {
		return nil
	}
	var missing []string
	for _, name := range sortedKeys(s.Properties) {
		prop := s.Properties[name]
		path := prefix + name
		level := "###"
		if depth > 0 {
			level = "####"
		}
		w("%s `%s`\n\n", level, path)
		w("%s\n\n", constraints(&prop, slices.Contains(s.Required, name)))
		if strings.TrimSpace(prop.Description) == "" {
			missing = append(missing, path)
		} else {
			w("%s\n\n", markdown(prop.Description))
		}
		for _, rule := range prop.XValidations {
			w("- Rule: %s (`%s`)\n", escapeText(rule.Message), rule.Rule)
		}
		if len(prop.XValidations) > 0 {
			w("\n")
		}
		child, childPrefix := children(&prop, path)
		missing = append(missing, renderFields(w, childPrefix, child, depth+1)...)
	}
	return missing
}

// children is the schema whose properties are nested under a field: the
// field's own, its array items' or its map values'.
func children(s *apiextensionsv1.JSONSchemaProps, path string) (*apiextensionsv1.JSONSchemaProps, string) {
	switch {
	case len(s.Properties) > 0:
		return s, path + "."
	case s.Items != nil && s.Items.Schema != nil:
		return children(s.Items.Schema, path+"[]")
	case s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil:
		return children(s.AdditionalProperties.Schema, path+".<key>")
	}
	return nil, ""
}

func schemaTypeName(s *apiextensionsv1.JSONSchemaProps) string {
	switch {
	case s.XIntOrString:
		return "integer or string"
	case s.Type == "array" && s.Items != nil && s.Items.Schema != nil:
		return "[]" + schemaTypeName(s.Items.Schema)
	case s.Type == "object" && s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil:
		return "map[string]" + schemaTypeName(s.AdditionalProperties.Schema)
	case s.Type == "object" && len(s.Properties) == 0 && s.XPreserveUnknownFields != nil && *s.XPreserveUnknownFields:
		return "object (any fields)"
	case s.Type == "" && len(s.AnyOf) > 0:
		var types []string
		for _, a := range s.AnyOf {
			types = append(types, schemaTypeName(&a))
		}
		return strings.Join(types, " or ")
	case s.Format != "":
		return s.Type + " (" + s.Format + ")"
	case s.Type == "":
		return "any"
	}
	return s.Type
}

func constraints(s *apiextensionsv1.JSONSchemaProps, required bool) string {
	parts := []string{"`" + schemaTypeName(s) + "`"}
	if required {
		parts = append(parts, "required")
	}
	if s.Default != nil {
		parts = append(parts, "default `"+string(s.Default.Raw)+"`")
	}
	if len(s.Enum) > 0 {
		var values []string
		for _, e := range s.Enum {
			values = append(values, "`"+strings.Trim(string(e.Raw), `"`)+"`")
		}
		parts = append(parts, "one of "+strings.Join(values, ", "))
	}
	if s.Minimum != nil {
		parts = append(parts, fmt.Sprintf("minimum %g", *s.Minimum))
	}
	if s.Maximum != nil {
		parts = append(parts, fmt.Sprintf("maximum %g", *s.Maximum))
	}
	if s.MinLength != nil {
		parts = append(parts, fmt.Sprintf("at least %d characters", *s.MinLength))
	}
	if s.MaxLength != nil {
		parts = append(parts, fmt.Sprintf("at most %d characters", *s.MaxLength))
	}
	if s.MinItems != nil {
		parts = append(parts, fmt.Sprintf("at least %d items", *s.MinItems))
	}
	if s.MaxItems != nil {
		parts = append(parts, fmt.Sprintf("at most %d items", *s.MaxItems))
	}
	if s.Pattern != "" {
		parts = append(parts, "pattern `"+s.Pattern+"`")
	}
	return strings.Join(parts, " · ")
}

// markdown turns a doc comment into Markdown, following Go doc comment
// conventions: indented lines after a blank line are code, "* " and "- "
// lines are list items (nested when indented), and other indented lines
// continue the line before. Text is escaped so that <instance> or pgaudit.*
// shows as written.
func markdown(text string) string {
	var out []string
	inCode, inList := false, false
	prevBlank := true
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		indented := trimmed != "" && line != strings.TrimLeft(line, " \t")
		if inCode {
			if indented || trimmed == "" {
				out = append(out, codeLine(line))
				continue
			}
			out = append(trimTrailingBlank(out), "```", "")
			inCode = false
		}
		item, bullet := listItem(trimmed)
		switch {
		case trimmed == "":
			out = append(out, "")
			inList = false
		case indented && prevBlank && !bullet:
			out = append(out, "```text", codeLine(line))
			inCode = true
		case bullet && indented:
			out = append(out, "  - "+escapeText(item))
			inList = true
		case bullet:
			out = append(out, "- "+escapeText(item))
			inList = true
		case indented:
			out = append(out, "  "+escapeText(trimmed))
		default:
			if inList {
				// Ends the list rather than continuing its last item.
				out = append(out, "")
				inList = false
			}
			out = append(out, escapeText(line))
		}
		prevBlank = trimmed == ""
	}
	if inCode {
		out = append(trimTrailingBlank(out), "```")
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func listItem(line string) (string, bool) {
	for _, marker := range []string{"* ", "- "} {
		if item, ok := strings.CutPrefix(line, marker); ok {
			return item, true
		}
	}
	return "", false
}

func codeLine(line string) string {
	return strings.TrimPrefix(strings.TrimPrefix(line, "\t"), "  ")
}

func trimTrailingBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// escapeText escapes Markdown and HTML outside of `code spans`.
func escapeText(line string) string {
	parts := strings.Split(line, "`")
	if len(parts)%2 == 0 {
		// An unpaired backtick: no code spans.
		return escapePlain(line)
	}
	for i := 0; i < len(parts); i += 2 {
		parts[i] = escapePlain(parts[i])
	}
	return strings.Join(parts, "`")
}

var plainEscaper = strings.NewReplacer(
	`\`, `\\`, "<", "&lt;", ">", "&gt;", "*", `\*`, "[", `\[`, "]", `\]`, "`", "\\`", "|", `\|`,
)

// escapePlain escapes text with no code spans, including a leading # that
// would turn the line into a heading.
func escapePlain(s string) string {
	s = plainEscaper.Replace(s)
	if strings.HasPrefix(strings.TrimLeft(s, " "), "#") {
		s = strings.Replace(s, "#", `\#`, 1)
	}
	return s
}

// anchor is GitHub's anchor of a heading.
func anchor(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	return b.String()
}

func hasFields(s *common.ParametersSchema) bool {
	return s != nil && s.OpenAPIV3Schema != nil && len(s.OpenAPIV3Schema.Properties) > 0
}
