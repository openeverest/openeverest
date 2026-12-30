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

package openeverest

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// schemaNode is the part of a JSON schema that TestSchemaDeclaresTheValues
// reads.
type schemaNode struct {
	Properties           map[string]schemaNode `json:"properties"`
	AdditionalProperties any                   `json:"additionalProperties"`
}

// TestSchemaDeclaresTheValues fails when values.schema.json and values.yaml
// don't declare the same values. Helm validates values.yaml against the
// schema, so a value missing from the schema fails every render; this test
// catches the other way round: a value the schema still declares after
// values.yaml dropped it. An object values.yaml leaves empty, such as
// server.oidc, may declare values it doesn't set.
func TestSchemaDeclaresTheValues(t *testing.T) {
	t.Parallel()

	var values map[string]any
	b, err := Chart.ReadFile("values.yaml")
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(b, &values))
	var schema schemaNode
	b, err = Chart.ReadFile("values.schema.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &schema))
	require.Equal(t, false, schema.AdditionalProperties, "the schema refuses values the chart doesn't have")

	var walk func(path []string, s schemaNode, v map[string]any)
	walk = func(path []string, s schemaNode, v map[string]any) {
		if s.AdditionalProperties != false || len(v) == 0 {
			return
		}
		for _, k := range slices.Sorted(maps.Keys(s.Properties)) {
			p := append(slices.Clone(path), k)
			value, ok := v[k]
			if !ok {
				// global is Helm's, for the subcharts.
				assert.True(t, len(path) == 0 && k == "global", "values.schema.json declares %s, which values.yaml doesn't have", strings.Join(p, "."))
				continue
			}
			if m, ok := value.(map[string]any); ok {
				walk(p, s.Properties[k], m)
			}
		}
	}
	walk(nil, schema, values)
}
