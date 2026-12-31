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

// Command preset-crds adapts the preset CRDs it is given, which embed the
// Instance spec, to what a preset is, and writes them back.
//
// controller-gen copies the Instance spec's rules and defaults into the
// preset CRDs. A preset is a template that clients read when they create an
// Instance: nothing reconciles from it, and clients copy its values into the
// Instance. So the command removes from them:
//
//   - the CEL transition rules, those that read oldSelf: a rule that guards
//     a running Instance against a change protects nothing on a preset, and
//     would break a Helm upgrade of a chart that ships presets. Rules that
//     read only self stay.
//   - the defaults: the API server would store each one on every preset,
//     and clients would copy it into every Instance created from it, pinning
//     a server default the user never chose. The Instance CRD applies the
//     defaults itself when the Instance is created.
package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"

	"sigs.k8s.io/yaml"
)

const validationsKey = "x-kubernetes-validations"

// transition matches a rule that reads the old object.
var transition = regexp.MustCompile(`\boldSelf\b`)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: preset-crds CRD_FILE...")
		os.Exit(2)
	}
	for _, file := range os.Args[1:] {
		if err := stripFile(file); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", file, err)
			os.Exit(1)
		}
	}
}

func stripFile(file string) error {
	data, err := os.ReadFile(file) //nolint:gosec // a manifest of this repository
	if err != nil {
		return err
	}
	stripped, err := strip(data)
	if err != nil {
		return err
	}
	if bytes.Equal(stripped, data) {
		return nil
	}
	return os.WriteFile(file, stripped, 0o600) //nolint:gosec // a manifest of this repository
}

// strip returns the manifest without its transition rules and the defaults
// of its schemas, rendered the way controller-gen renders it.
func strip(data []byte) ([]byte, error) {
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	if stripNode(obj)+stripDefaults(obj) == 0 {
		return data, nil
	}
	out, err := yaml.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	return append([]byte("---\n"), out...), nil
}

// stripNode removes the transition rules under node and returns how many
// it removed.
func stripNode(node any) int {
	removed := 0
	switch n := node.(type) {
	case map[string]any:
		if rules, ok := n[validationsKey].([]any); ok {
			kept := make([]any, 0, len(rules))
			for _, r := range rules {
				rule, _ := r.(map[string]any)
				if expr, _ := rule["rule"].(string); transition.MatchString(expr) {
					removed++
					continue
				}
				kept = append(kept, r)
			}
			if len(kept) == 0 {
				delete(n, validationsKey)
			} else {
				n[validationsKey] = kept
			}
		}
		for _, v := range n {
			removed += stripNode(v)
		}
	case []any:
		for _, v := range n {
			removed += stripNode(v)
		}
	}
	return removed
}

// stripDefaults removes the defaults of the schemas of every version of the
// CRD obj and returns how many it removed.
func stripDefaults(obj map[string]any) int {
	spec, _ := obj["spec"].(map[string]any)
	versions, _ := spec["versions"].([]any)
	removed := 0
	for _, v := range versions {
		version, _ := v.(map[string]any)
		schema, _ := version["schema"].(map[string]any)
		removed += stripSchemaDefaults(schema["openAPIV3Schema"])
	}
	return removed
}

// stripSchemaDefaults removes the defaults of the schema node and of the
// schemas under it, and returns how many it removed. It walks the schema
// keywords only, so a property named default is kept.
func stripSchemaDefaults(node any) int {
	schema, ok := node.(map[string]any)
	if !ok {
		return 0
	}
	removed := 0
	if _, ok := schema["default"]; ok {
		delete(schema, "default")
		removed++
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		for _, p := range properties {
			removed += stripSchemaDefaults(p)
		}
	}
	removed += stripSchemaDefaults(schema["items"])
	removed += stripSchemaDefaults(schema["additionalProperties"])
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		if list, ok := schema[key].([]any); ok {
			for _, s := range list {
				removed += stripSchemaDefaults(s)
			}
		}
	}
	return removed
}
