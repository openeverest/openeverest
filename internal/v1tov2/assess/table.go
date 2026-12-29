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

package assess

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

const (
	// none stands for an empty cell of a table.
	none = "-"
	// noRelease stands for an extension no release can take over.
	noRelease = "none"
)

// WriteTable writes a for people: the v1 installation, a table of its
// engines, the provider releases chosen and why, a table of its databases,
// the names that change, each finding with its remedy, and the result.
func (a *Assessment) WriteTable(w io.Writer) error {
	a.writeInstallation(w)
	if err := a.writeEngines(w); err != nil {
		return err
	}
	if err := a.writeProviders(w); err != nil {
		return err
	}
	if err := a.writeDatabases(w); err != nil {
		return err
	}
	if err := a.writeNames(w); err != nil {
		return err
	}
	a.writeFindings(w)
	a.writeResult(w)
	return nil
}

func (a *Assessment) writeInstallation(w io.Writer) {
	inv := a.Inventory
	if rel := inv.Release; rel != nil {
		fmt.Fprintf(w, "OpenEverest v1 %s: Helm release %s in %s, revision %d, %s.\n",
			rel.ChartVersion, rel.Name, rel.Namespace, rel.Revision, rel.Status,
		)
	} else {
		fmt.Fprintf(w, "OpenEverest v1: no Helm release found in %s.\n", inv.Namespace)
	}
	namespaces := none
	if len(inv.DBNamespaces) > 0 {
		namespaces = strings.Join(inv.DBNamespaces, ", ")
	}
	fmt.Fprintf(w, "DB namespaces: %s.\n", namespaces)
}

func (a *Assessment) writeEngines(w io.Writer) error {
	if len(a.Engines) == 0 {
		return nil
	}
	fmt.Fprintln(w)
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "ENGINE\tOPERATOR\tPROVIDER\tDATABASES\tBLOCKERS\tWARNINGS")
	for _, e := range a.Engines {
		versions := none
		if len(e.OperatorVersions) > 0 {
			versions = strings.Join(e.OperatorVersions, ", ")
		}
		databases := len(a.Inventory.DatabasesOf(e.Engine))
		provider := a.providerCell(providers.Extension(e.Engine), e.Provider)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\n",
			e.Engine, versions, provider, databases, count(e.Findings, Blocker), count(e.Findings, Warning),
		)
	}
	return tw.Flush()
}

// providerCell shows the release chosen for e: none when no release
// qualifies, and - when nothing was chosen for e.
func (a *Assessment) providerCell(e providers.Extension, p *ProviderRelease) string {
	switch {
	case p != nil:
		return p.Name + " " + p.Version
	case a.Providers.Selection(e) != nil:
		return noRelease
	default:
		return none
	}
}

// writeProviders writes, for each engine and monitoring-pmm, the release
// chosen and why. The findings say why a release that wasn't chosen breaks
// the rules.
func (a *Assessment) writeProviders(w io.Writer) error {
	res := a.Providers
	if res == nil || len(res.Selections) == 0 {
		return nil
	}
	index := res.Index.Source
	if res.Index.GeneratedAt != "" {
		index += ", generated " + res.Index.GeneratedAt
	}
	fmt.Fprintf(w, "\nProvider releases, from the index %s, for OpenEverest contract versions %s to %s:\n",
		index, res.Contract.Min, res.Contract.Current,
	)
	// The engines in the order of the table of engines, then monitoring.
	order := make([]providers.Extension, 0, len(a.Engines)+1)
	for _, e := range a.Engines {
		order = append(order, providers.Extension(e.Engine))
	}
	order = append(order, providers.PMM)
	tw := newTabWriter(w)
	for _, e := range order {
		sel := res.Selection(e)
		if sel == nil {
			continue
		}
		chosen := noRelease
		if sel.Chosen != nil {
			chosen = sel.Name + " " + sel.Chosen.Version
		}
		fmt.Fprintf(tw, "  %s\t%s: %s.\n", sel.Extension, chosen, sel.Reason)
	}
	return tw.Flush()
}

func (a *Assessment) writeDatabases(w io.Writer) error {
	fmt.Fprintln(w)
	if len(a.Databases) == 0 {
		fmt.Fprintln(w, "No databases.")
		return nil
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "DATABASE\tENGINE\tVERSION\tCRVERSION\tSTATUS\tPROVIDER\tBLOCKERS\tWARNINGS")
	for _, d := range a.Databases {
		provider := a.providerCell(providers.Extension(d.Engine), d.Provider)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n",
			d.Key(), d.Engine, cell(d.EngineVersion), cell(d.CRVersion), cell(d.Status), provider,
			count(d.Findings, Blocker), count(d.Findings, Warning),
		)
	}
	return tw.Flush()
}

func (a *Assessment) writeFindings(w io.Writer) {
	writeSection(w, "Installation", a.Findings)
	for _, e := range a.Engines {
		writeSection(w, "Engine "+string(e.Engine), e.Findings)
	}
	for _, d := range a.Databases {
		writeSection(w, "Database "+d.Key(), d.Findings)
	}
}

func writeSection(w io.Writer, title string, findings []Finding) {
	if len(findings) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s:\n", title)
	for _, f := range findings {
		severity := string(f.Severity)
		if f.Ignored {
			severity = "ignored"
		}
		fmt.Fprintf(w, "  %-8s %s: %s\n", severity, f.Code, f.Message)
		fmt.Fprintf(w, "  %-8s Remedy: %s\n", "", f.Remedy)
	}
}

func (a *Assessment) writeResult(w io.Writer) {
	fmt.Fprintln(w)
	result := "nothing blocks the upgrade"
	if a.Blocked {
		result = "the upgrade is blocked"
	}
	if a.Count(Blocker)+a.Count(Warning)+len(a.Ignored()) > 0 {
		result += " (" + a.Counts() + ")"
	}
	fmt.Fprintf(w, "Result: %s.\n", result)
}

// Counts counts the findings, e.g. "2 blockers, 1 warning".
func (a *Assessment) Counts() string {
	counts := plural(a.Count(Blocker), "blocker") + ", " + plural(a.Count(Warning), "warning")
	if ignored := a.Ignored(); len(ignored) > 0 {
		names := make([]string, len(ignored))
		for i, c := range ignored {
			names[i] = string(c)
		}
		counts += "; ignored: " + strings.Join(names, ", ")
	}
	return counts
}

func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

func cell(s string) string {
	if s == "" {
		return none
	}
	return s
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
