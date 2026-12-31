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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateDefaultTopology(t *testing.T) {
	t.Parallel()

	const (
		config = "config:\n  components:\n    engine: {}\n"
		form   = config + "ui:\n  sections:\n    resources:\n      components:\n        nodes:\n          uiType: number\n          path: spec.components.engine.replicas\n"
		empty  = config + "ui:\n  sections: {}\n"
	)

	tests := map[string]struct {
		defaultTopology string
		topologies      map[string]string
		err             string
	}{
		"declared, with a form": {
			defaultTopology: "sharded",
			topologies:      map[string]string{"replicaSet": form, "sharded": form},
		},
		"no topologies": {},
		"no form in the whole provider": {
			defaultTopology: "sharded",
			topologies:      map[string]string{"replicaSet": config, "sharded": config},
		},
		"not declared": {
			topologies: map[string]string{"replicaSet": form, "sharded": form},
			err:        "defaultTopology is not set; set it to the topology the provider runs when an Instance names none (declared: replicaSet, sharded)",
		},
		"not declared, single topology": {
			topologies: map[string]string{"replicaSet": form},
			err:        "defaultTopology is not set",
		},
		"unknown": {
			defaultTopology: "shards",
			topologies:      map[string]string{"replicaSet": form, "sharded": form},
			err:             `defaultTopology "shards" is not a topology of the provider (declared: replicaSet, sharded)`,
		},
		"without a form": {
			defaultTopology: "sharded",
			topologies:      map[string]string{"replicaSet": form, "sharded": config},
			err:             `defaultTopology "sharded" has no form; add ui.sections to topologies/sharded/topology.yaml`,
		},
		"with an empty form": {
			defaultTopology: "sharded",
			topologies:      map[string]string{"replicaSet": form, "sharded": empty},
			err:             `defaultTopology "sharded" has no form`,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			defDir := writeDefinition(t, "versions: []\n")
			if tt.defaultTopology != "" {
				providerYAML := "name: test-provider\ndefaultTopology: " + tt.defaultTopology + "\ncomponents:\n  engine:\n    type: mongod\n"
				require.NoError(t, os.WriteFile(filepath.Join(defDir, "provider.yaml"), []byte(providerYAML), 0o600))
			}
			for topology, content := range tt.topologies {
				dir := filepath.Join(defDir, "topologies", topology)
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "topology.yaml"), []byte(content), 0o600))
			}
			cfg, err := Assemble(defDir)
			require.NoError(t, err)

			err = ValidateDefaultTopology(cfg)

			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestRunRejectsUndeclaredDefaultTopology(t *testing.T) {
	t.Parallel()

	defDir := writeDefinition(t, "versions: []\n")
	dir := filepath.Join(defDir, "topologies", "replicaSet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "topology.yaml"), []byte("config: {}\n"), 0o600))

	err := Run(Options{DefinitionDir: defDir, ChartDir: t.TempDir()})

	require.ErrorContains(t, err, "defaultTopology is not set")
}
