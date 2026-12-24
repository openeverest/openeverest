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

// formModes returns the form modes a group's `modes` can name (FormMode in
// the UI).
func formModes() []string {
	return []string{"new", "edit", "restore", "import"}
}

// groupModeBoolFlags returns the boolean flags a mode of a group's `modes`
// reads with a truthy check.
func groupModeBoolFlags() []string {
	return []string{"hidden", "disabled"}
}

// groupModeStringFlags returns the string flags a mode of a group's `modes`
// copies onto the group (e.g. a mode-aware description).
func groupModeStringFlags() []string {
	return []string{"description"}
}

// groupModeFlags returns every flag a mode of a group's `modes` may name.
func groupModeFlags() []string {
	return append(groupModeBoolFlags(), groupModeStringFlags()...)
}

// validateGroupModes mirrors lintGroupModes in the UI. applyModeOverrides reads
// `modes.<mode>.hidden` / `.disabled` (truthy check) and `.description` (string)
// of a group for the form's own mode only. So a mode it never visits, a flag it
// never reads and a flag of the wrong type (`hidden: "false"` is truthy and
// hides the group) all pass silently, as does a `modes` or mode entry that
// isn't a map; this reports each. Groups are the items
// with `uiType` group or hidden holding `components`. A map's `itemTemplate`
// is not one of them: group modes on it are a map option the UI ignores.
//
//	monitoring:
//	  uiType: group
//	  modes:
//	    restor: {hidden: true}       # group-modes-unknown-mode: no such form mode
//	    edit: {readOnly: true}       # group-modes-unknown-flag: only hidden, disabled, description are read
//	    new: {hidden: "false"}       # group-modes-invalid-flag: not a boolean
//	    import: true                 # group-modes-not-a-map: no flags to read
func validateGroupModes(topology string, sections map[string]any) []Issue {
	issues := make([]Issue, 0, len(sections))
	for _, key := range sortedKeys(sections) {
		section, _ := sections[key].(map[string]any)
		components, _ := section["components"].(map[string]any)
		issues = append(issues, findGroupModes(topology, components, []string{key})...)
	}
	return issues
}

func findGroupModes(topology string, components map[string]any, parent []string) []Issue {
	var issues []Issue
	for _, key := range sortedKeys(components) {
		item, ok := components[key].(map[string]any)
		if !ok {
			continue
		}
		keyPath := slices.Concat(parent, []string{key})
		if isGroupItem(item) {
			issues = append(issues, checkGroupModes(topology, item, keyPath)...)
		}
		if children, ok := item["components"].(map[string]any); ok {
			issues = append(issues, findGroupModes(topology, children, keyPath)...)
		}
		// A map's row is not a group the form draws; `itemTemplate.modes` is a
		// map option the UI ignores, reported by lintFields.
		if row, ok := item[keyItemTemplate].(map[string]any); ok {
			rowPath := slices.Concat(keyPath, []string{keyItemTemplate})
			if children, ok := row["components"].(map[string]any); ok {
				issues = append(issues, findGroupModes(topology, children, rowPath)...)
			}
		}
	}
	return issues
}

// isGroupItem reports whether the UI treats item as a group (isComponentGroup):
// a group or hidden `uiType` and a `components` key.
func isGroupItem(item map[string]any) bool {
	if uiType := item["uiType"]; uiType != uiTypeGroup && uiType != uiTypeHidden {
		return false
	}
	_, hasComponents := item["components"]
	return hasComponents
}

// modesFindings holds what one group's `modes` gets wrong, each as the quoted
// or dotted names of the offenders.
type modesFindings struct {
	notMaps, unknownModes, unknownFlags, invalidFlags []string
}

// scanGroupModes collects the offenders of one group's `modes`. A `modes`, or
// a mode entry, that is not a map is reported and not read further: the UI
// reads nothing from it.
func scanGroupModes(group map[string]any) modesFindings {
	var notMaps, unknownModes, unknownFlags, invalidFlags []string
	rawModes, hasModes := group["modes"]
	modes, modesIsMap := rawModes.(map[string]any)
	if hasModes && !modesIsMap {
		notMaps = append(notMaps, `"modes"`)
	}
	for _, mode := range sortedKeys(modes) {
		if !slices.Contains(formModes(), mode) {
			unknownModes = append(unknownModes, fmt.Sprintf("%q", mode))
		}
		flags, entryIsMap := modes[mode].(map[string]any)
		if !entryIsMap {
			notMaps = append(notMaps, fmt.Sprintf("%q", "modes."+mode))
			continue
		}
		for _, flag := range sortedKeys(flags) {
			at := fmt.Sprintf("%s.%s", mode, flag)
			if !slices.Contains(groupModeFlags(), flag) {
				unknownFlags = append(unknownFlags, at)
				continue
			}
			if slices.Contains(groupModeBoolFlags(), flag) {
				if _, isBool := flags[flag].(bool); !isBool {
					invalidFlags = append(invalidFlags, at)
				}
				continue
			}
			if slices.Contains(groupModeStringFlags(), flag) {
				if _, isString := flags[flag].(string); !isString {
					invalidFlags = append(invalidFlags, at)
				}
			}
		}
	}
	return modesFindings{notMaps, unknownModes, unknownFlags, invalidFlags}
}

// checkGroupModes returns the issues of one group's `modes`, one per rule that
// matched, in the order the rules are listed in README.md.
func checkGroupModes(topology string, group map[string]any, keyPath []string) []Issue {
	found := scanGroupModes(group)
	rules := []struct {
		rule      Rule
		offenders []string
		message   string
	}{
		{
			RuleGroupModesNotAMap, found.notMaps,
			"sets %s to something other than a map (`modes: {<form mode>: {hidden: true}}`), so the UI reads nothing from it",
		},
		{
			RuleGroupModesUnknownMode, found.unknownModes,
			"has modes for %s, which are not form modes (" + strings.Join(formModes(), ", ") + "), so the UI never applies them",
		},
		{
			RuleGroupModesUnknownFlag, found.unknownFlags,
			"sets %s in its modes, but a group's modes only read " +
				strings.Join(groupModeBoolFlags(), ", ") + " (boolean) and " +
				strings.Join(groupModeStringFlags(), ", ") + " (string), so the UI ignores them",
		},
		{
			RuleGroupModesInvalidFlag, found.invalidFlags,
			"sets %s in its modes to the wrong type (" +
				strings.Join(groupModeBoolFlags(), " / ") + " must be true or false; " +
				strings.Join(groupModeStringFlags(), " / ") +
				" must be a string). The UI reads a non-boolean hidden/disabled as its truthiness (such as the text \"false\" as true)",
		},
	}

	field := strings.Join(keyPath, ".")
	issues := make([]Issue, 0, len(rules))
	for _, r := range rules {
		if len(r.offenders) == 0 {
			continue
		}
		issues = append(issues, Issue{
			Rule:     r.rule,
			Topology: topology,
			Field:    field,
			Message:  fmt.Sprintf(r.message, strings.Join(r.offenders, ", ")),
		})
	}
	return issues
}
