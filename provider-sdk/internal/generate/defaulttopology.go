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
	"fmt"
	"strings"
)

// ValidateDefaultTopology checks that a provider with topologies declares
// which one it runs for an Instance that names none, and that the topology has
// a form. The UI pre-selects it for a new Instance, whose topology cannot be
// changed later, and edits an Instance that names none with its form.
//
// A provider that ships no form at all is not created from the UI, so it only
// has to declare the default.
func ValidateDefaultTopology(cfg *AssembledConfig) error {
	if len(cfg.Topologies) == 0 && cfg.DefaultTopology == "" {
		return nil
	}
	declared := strings.Join(sortedKeys(cfg.Topologies), ", ")
	if cfg.DefaultTopology == "" {
		return fmt.Errorf("provider.yaml: defaultTopology is not set; set it to the topology the provider runs when an Instance names none (declared: %s)", declared)
	}
	if _, ok := cfg.Topologies[cfg.DefaultTopology]; !ok {
		return fmt.Errorf("provider.yaml: defaultTopology %q is not a topology of the provider (declared: %s)", cfg.DefaultTopology, declared)
	}
	if len(cfg.UISchema) > 0 && !hasForm(cfg.UISchema[cfg.DefaultTopology]) {
		return fmt.Errorf("provider.yaml: defaultTopology %q has no form; add ui.sections to topologies/%[1]s/topology.yaml", cfg.DefaultTopology)
	}
	return nil
}

func hasForm(ui any) bool {
	schema, _ := ui.(map[string]any)
	sections, _ := schema["sections"].(map[string]any)
	return len(sections) > 0
}
