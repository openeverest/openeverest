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

// Command strip-transition-rules removes the CEL transition rules, those
// that read oldSelf, from the CRDs it is given, and writes them back.
//
// The preset CRDs embed the Instance spec, and controller-gen copies its
// rules into them. A preset is a template that clients read when they
// create an Instance: nothing reconciles from it, so a rule that guards a
// running Instance against a change protects nothing there, and would
// break a Helm upgrade of a chart that ships presets. Rules that read only
// self stay.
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
		fmt.Fprintln(os.Stderr, "usage: strip-transition-rules CRD_FILE...")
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

// strip returns the manifest without its transition rules, rendered the
// way controller-gen renders it.
func strip(data []byte) ([]byte, error) {
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		return nil, err
	}
	if stripNode(obj) == 0 {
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
