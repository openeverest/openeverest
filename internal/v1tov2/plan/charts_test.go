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

package plan

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
)

// chartWithDependencies returns a provider chart as provider-percona-server-mongodb
// 0.7.0 has it: its operator is a dependency under an alias, which a
// template reads in .Chart.Dependencies, and another dependency is
// disabled and fails if rendered.
func chartWithDependencies() *chart.Chart {
	sub := func(name, template string) *chart.Chart {
		return &chart.Chart{
			Metadata:  &chart.Metadata{APIVersion: chart.APIVersionV2, Name: name, Version: "1.0.0"},
			Templates: []*chart.File{{Name: "templates/t.yaml", Data: []byte(template)}},
			Values:    make(map[string]any),
		}
	}
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2, Name: "provider-test", Version: "0.7.0",
			Dependencies: []*chart.Dependency{
				{Name: "psmdb-operator", Alias: "operator", Version: "1.0.0"},
				{Name: "extra", Version: "1.0.0", Condition: "extra.enabled"},
			},
		},
		Values: map[string]any{"extra": map[string]any{"enabled": false}},
		Templates: []*chart.File{{Name: "templates/provider.yaml", Data: []byte(`
{{- $operator := "" }}
{{- range .Chart.Dependencies }}{{ if eq .Name "operator" }}{{ $operator = .Version }}{{ end }}{{ end }}
{{- if not $operator }}{{ fail "operator dependency not found in .Chart.Dependencies" }}{{ end }}
apiVersion: core.openeverest.io/v1alpha1
kind: Provider
metadata:
  name: provider-test
---
apiVersion: backup.openeverest.io/v1alpha1
kind: BackupClass
metadata:
  name: provider-test
`)}},
	}
	ch.AddDependency(
		sub("psmdb-operator", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: operator\n"),
		sub("extra", `{{ fail "a disabled dependency is rendered" }}`),
	)
	return ch
}

func TestRenderClassesWithDependencies(t *testing.T) {
	t.Parallel()
	cl, err := renderClasses(chartWithDependencies(), "provider-test", "everest-system")
	require.NoError(t, err)
	require.NotNil(t, cl.Provider)
	assert.Equal(t, "provider-test", cl.Provider.Name)
	assert.Len(t, cl.BackupClasses, 1)
}
