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
	"strings"
)

const (
	groupTypeAccordion = "accordion"
	groupTypeBordered  = "bordered"
	groupTypeLine      = "line"
	directionRow       = "row"
	directionColumn    = "column"
)

// validateGroups mirrors lintGroups in the UI: it reports the group settings
// the UI doesn't know. It renders such a group without chrome (groupType) or as
// a column (direction).
//
//	resources:                             # group-unknown-type
//	  uiType: group
//	  groupType: line
//	limits:                                # group-unknown-direction
//	  uiType: group
//	  groupParams: {direction: horizontal}
func validateGroups(topology string, sections map[string]any) []Issue {
	issues := make([]Issue, 0, len(sections))
	for _, key := range sortedKeys(sections) {
		section, _ := sections[key].(map[string]any)
		components, _ := section["components"].(map[string]any)
		issues = append(issues, findUnknownGroupSettings(topology, components, []string{key})...)
	}
	return issues
}

func findUnknownGroupSettings(topology string, components map[string]any, parent []string) []Issue {
	var issues []Issue
	for _, key := range sortedKeys(components) {
		item, _ := components[key].(map[string]any)
		keyPath := slices.Concat(parent, []string{key})
		if item["uiType"] == uiTypeGroup {
			for _, f := range lintGroup(item) {
				issues = append(issues, Issue{
					Rule:     f.rule,
					Topology: topology,
					Group:    strings.Join(keyPath, "."),
					Message:  f.message,
				})
			}
		}
		if children, ok := item["components"].(map[string]any); ok {
			issues = append(issues, findUnknownGroupSettings(topology, children, keyPath)...)
		}
		// A map declares its row in `itemTemplate`, written like any group.
		if row, ok := item[itemTemplateKey].(map[string]any); ok {
			issues = append(issues, findUnknownGroupSettings(topology, map[string]any{itemTemplateKey: row}, keyPath)...)
		}
	}
	return issues
}

func lintGroup(group map[string]any) []finding {
	var findings []finding
	switch groupType, ok := group["groupType"]; {
	case !ok, groupType == groupTypeAccordion, groupType == groupTypeBordered, groupType == groupTypeToggleable:
	case groupType == groupTypeLine:
		findings = append(findings, finding{
			rule:    RuleGroupUnknownType,
			message: `sets groupType "line", which was removed; use groupParams: {direction: row}`,
		})
	default:
		findings = append(findings, finding{
			rule:    RuleGroupUnknownType,
			message: fmt.Sprintf("sets an unknown groupType %q, so the UI renders it as a plain group", fmt.Sprint(groupType)),
		})
	}
	params, _ := group["groupParams"].(map[string]any)
	if direction, ok := params["direction"]; ok && direction != directionRow && direction != directionColumn {
		findings = append(findings, finding{
			rule:    RuleGroupUnknownDirection,
			message: fmt.Sprintf("sets groupParams.direction to %q instead of row or column, so the UI renders it as a column", fmt.Sprint(direction)),
		})
	}
	return findings
}
