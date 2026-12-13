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

package uischema

import (
	"fmt"
	"slices"
)

// reservedStaticStepIDs mirrors RESERVED_STATIC_STEP_IDS in the UI
// (pages/database-form/database-form-body/steps/constants.ts).
var reservedStaticStepIDs = []string{"import", "backups", "pod-scheduling"}

// validateStaticStepCollisions reports each section whose key is a built-in
// wizard step's id. The UI shows that step instead of the section, so the
// section's fields can't be filled in, while its rules still apply.
//
//	backups:                 # static-step-collision
//	  components: {...}
func validateStaticStepCollisions(topology string, sections map[string]any) []Issue {
	var issues []Issue
	for _, key := range sortedKeys(sections) {
		if !slices.Contains(reservedStaticStepIDs, key) {
			continue
		}
		issues = append(issues, Issue{
			Rule:     RuleStaticStepCollision,
			Topology: topology,
			Field:    key,
			Message: fmt.Sprintf("section key %q is the id of a built-in step, which the UI shows instead of this section; rename the section",
				key,
			),
		})
	}
	return issues
}
