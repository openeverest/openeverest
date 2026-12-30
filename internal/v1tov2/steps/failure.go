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

package steps

import (
	"fmt"
	"io"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

// Tool is the name of the tool's binary, in the commands a Failure names.
const Tool = "openeverest-v1-to-v2"

// IssuesURL is where to report what the tool can't fix.
const IssuesURL = "https://github.com/openeverest/openeverest/issues"

// Failure is the error of a step that failed, in the terms of the error
// contract: what failed, what it means for the databases, whether running
// the phase again is safe, and what to run next.
type Failure struct { //nolint:errname // the error contract's name, as the report and the progress record call it.
	// Phase is the scope of the step: switch, or adopt/db-a/orders.
	Phase string
	// Step is the ID of the step in its scope.
	Step string
	// What is what failed.
	What string
	// Databases is the situation of the databases now.
	Databases string
	// RerunSafe is whether running the phase again is safe. The engine
	// sets it on a step's own Failure unless Unsafe is set or the error is
	// a verification failure.
	RerunSafe bool
	// Unsafe is set by a step whose Failure leaves the phase unsafe to run
	// again.
	Unsafe bool
	// NothingChanged is set by the engine when the step failed before any
	// write, so that a refusal exits 2, as before the phase starts.
	NothingChanged bool
	// Next is the command to run next, or what to do.
	Next string
	// Err is the error the step returned.
	Err error
}

func (f *Failure) Error() string {
	if f.Step == "" {
		return f.What
	}
	return fmt.Sprintf("%s/%s: %s", f.Phase, f.Step, f.What)
}

// Unwrap returns the error of the step.
func (f *Failure) Unwrap() error { return f.Err }

// ReportFailure returns f as the report and the progress record keep it.
func (f *Failure) ReportFailure() *report.Failure {
	return &report.Failure{
		Phase:     f.Phase,
		Step:      f.Step,
		What:      f.What,
		Databases: f.Databases,
		RerunSafe: f.RerunSafe,
		Next:      f.Next,
	}
}

// PrintFailure writes f as four labelled lines.
func PrintFailure(w io.Writer, f *report.Failure) {
	safe := "yes"
	if !f.RerunSafe {
		safe = "NO: a person must look first"
	}
	where := f.Phase
	if f.Step != "" {
		where += "/" + f.Step
	}
	fmt.Fprintf(w, "Failed          %s: %s\n", where, f.What)
	if f.Databases != "" {
		fmt.Fprintf(w, "Databases       %s\n", f.Databases)
	}
	fmt.Fprintf(w, "Safe to re-run  %s\n", safe)
	if f.Next != "" {
		fmt.Fprintf(w, "Next            %s\n", f.Next)
	}
}

// NextCommand returns the command that runs scope again: the phase, or
// the adoption of one database.
func NextCommand(scope string) string {
	phase, db, ok := strings.Cut(scope, "/")
	if !ok {
		return Tool + " " + phase
	}
	return Tool + " " + phase + " " + db
}

// collect is the Next of a failure a person must look at.
func collect(workdir string) string {
	return fmt.Sprintf("keep the cluster as it is, collect %s (with %s status --json), and open an issue at %s", workdir, Tool, IssuesURL)
}
