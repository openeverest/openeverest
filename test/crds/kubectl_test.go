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

package crds_test

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/crds"
)

// TestKubectlErgonomics checks that every OpenEverest kind is in the
// openeverest category, takes no built-in short name, and that each printer
// column reads a field its schema declares.
func TestKubectlErgonomics(t *testing.T) {
	t.Parallel()

	// The short names of the built-in kinds, which a CRD short name would
	// shadow or be shadowed by.
	builtinShortNames := []string{
		"cm", "cs", "csr", "ds", "deploy", "ep", "ev", "hpa", "ing", "limits", "netpol", "no", "ns",
		"pdb", "po", "psp", "pv", "pvc", "quota", "rc", "rs", "sa", "sc", "sts", "svc", "crd", "crds",
	}
	files, err := fs.Glob(crds.CRDs, "*.openeverest.io_*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	seen := map[string]string{}
	for _, file := range files {
		raw, err := fs.ReadFile(crds.CRDs, file)
		require.NoError(t, err)
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, yaml.Unmarshal(raw, crd))
		names := crd.Spec.Names

		assert.Contains(t, names.Categories, "openeverest", "%s is not in the openeverest category", file)
		for _, short := range names.ShortNames {
			assert.NotContains(t, builtinShortNames, short, "%s takes the built-in short name %q", file, short)
			assert.NotEqual(t, names.Singular, short, "%s has its singular name %q as a short name", file, short)
			if other, ok := seen[short]; ok {
				t.Errorf("%s and %s share the short name %q", file, other, short)
			}
			seen[short] = file
		}

		for _, version := range crd.Spec.Versions {
			for _, column := range version.AdditionalPrinterColumns {
				if strings.HasPrefix(column.JSONPath, ".metadata.") {
					continue
				}
				assert.True(t, schemaHasPath(*version.Schema.OpenAPIV3Schema, column.JSONPath),
					"%s %s: printer column %q reads %s, which the schema does not declare", file, version.Name, column.Name, column.JSONPath)
			}
		}
	}
}

// filterStep matches a JSONPath list filter such as [?(@.type=="Ready")].
var filterStep = regexp.MustCompile(`\[\?\(@\.[^)]*\)\]`)

// schemaHasPath reports whether a simple JSONPath (dotted fields, with list
// filters) names a property of schema.
func schemaHasPath(schema apiextensionsv1.JSONSchemaProps, path string) bool {
	path = filterStep.ReplaceAllString(path, ".[]")
	for step := range strings.SplitSeq(strings.TrimPrefix(path, "."), ".") {
		if step == "[]" {
			if schema.Items == nil || schema.Items.Schema == nil {
				return false
			}
			schema = *schema.Items.Schema
			continue
		}
		child, ok := schema.Properties[step]
		if !ok {
			return false
		}
		schema = child
	}
	return true
}
