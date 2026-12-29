// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"errors"
	"regexp"
	"strings"
)

// seriesCell is the first cell of a row of a compatibility table: a release
// series of the repository, such as `0.7.x`.
var seriesCell = regexp.MustCompile("^`[0-9]+\\.[0-9]+\\.x`$")

// addCompatRow adds to the compatibility table of a README, the table whose
// header has a column naming OpenEverest and whose rows start with a
// release series, a row for the series minor (such as 1.0) built against
// the core version core (such as 2.0.0), above the latest one. It copies the
// other columns of the latest row, such as the operator and Kubernetes
// versions, which the re-release does not change. The release workflows of
// the extensions refuse to release a series the table has no row for.
func addCompatRow(readme, minor, core string) (string, bool, error) {
	lines := strings.Split(readme, "\n")
	for i := 0; i+2 < len(lines); i++ {
		header := cells(lines[i])
		col := -1
		for j, c := range header {
			if j > 0 && strings.HasPrefix(c, "OpenEverest") {
				col = j
				break
			}
		}
		if col < 0 || !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "|-") && !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "| -") {
			continue
		}
		first := cells(lines[i+2])
		if len(first) != len(header) || !seriesCell.MatchString(first[0]) {
			continue
		}
		want := "`" + minor + ".x`"
		for k := i + 2; k < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[k]), "|"); k++ {
			if row := cells(lines[k]); len(row) > 0 && row[0] == want {
				return readme, false, nil
			}
		}
		row := append([]string(nil), first...)
		row[0] = want
		row[col] = "`" + core + "`"
		added := "| " + strings.Join(row, " | ") + " |"
		out := append(append(append([]string(nil), lines[:i+2]...), added), lines[i+2:]...)
		return strings.Join(out, "\n"), true, nil
	}
	return readme, false, errors.New("the README has no compatibility table: a table with an OpenEverest column whose rows start with a series such as `0.7.x`")
}

// cells returns the cells of a Markdown table row, or nil for a line that
// is not one.
func cells(line string) []string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") || len(line) < 2 {
		return nil
	}
	parts := strings.Split(line[1:len(line)-1], "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
