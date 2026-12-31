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

package names

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// WriteText writes rows as a table for people, one row per line: v1's
// object, v2's, what the migration does and why.
func WriteText(w io.Writer, rows []Row) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "V1\tV2\tCHANGE\tWHY")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s.\n", r.Object(), r.V2Object(), r.Change(), r.Reason)
	}
	return tw.Flush()
}

// WriteMarkdown writes rows as a Markdown table, for the documentation:
// Table's rows, with their placeholders and when each applies, or those
// For returns for an installation.
func WriteMarkdown(w io.Writer, rows []Row) error {
	if _, err := fmt.Fprintln(w, "| v1 | v2 | Change | When | Why |\n| --- | --- | --- | --- | --- |"); err != nil {
		return err
	}
	for _, r := range rows {
		when := r.When
		if when == "" {
			when = "always"
		}
		if _, err := fmt.Fprintf(w, "| %s | %s | %s | %s | %s. |\n",
			r.object(code), r.v2Object(code), cell(r.Change()), cell(when), cell(r.Reason),
		); err != nil {
			return err
		}
	}
	return nil
}

// code formats a name for Markdown, where MDX reads neither the < of a
// placeholder as a tag nor a { as an expression.
func code(s string) string {
	return "`" + s + "`"
}

// cell escapes s for a cell of a Markdown table and for MDX: its pipes, <
// and {.
func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "<", `\<`, "{", `\{`).Replace(s)
}
