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

// Command gen-authz generates the requirements table from the
// x-openeverest-authz extensions of api/openapi/http-api.yaml (spec 013 §4.10):
//
//   - internal/rbac/requirements.gen.go, the table the server enforces and
//     answers self-access reviews with;
//   - internal/rbac/resources.gen.go, the resource names, as gen-rbac-resources
//     generated them;
//   - ui/api/authz.gen.ts, the operations a review may ask about, their
//     params, and a helper that builds the params from a rendered object;
//   - internal/server/handlers/rbac/gates.gen.go, the RBAC handler's
//     methods that enforce the table, for the operations whose method is
//     not hand-written (see gates.go).
//
// It fails on an operation without x-openeverest-authz, so no operation is
// left undecided.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	specFile := flag.String("spec", "api/openapi/http-api.yaml", "the OpenAPI document")
	requirementsFile := flag.String("requirements", "internal/rbac/requirements.gen.go", "the Go requirements table to write")
	resourcesFile := flag.String("resources", "internal/rbac/resources.gen.go", "the Go resource names to write")
	tsFile := flag.String("ts", "ui/api/authz.gen.ts", "the TypeScript operations and helper to write")
	gatesFile := flag.String("gates", "internal/server/handlers/rbac/gates.gen.go", "the Go RBAC handler gates to write")
	flag.Parse()

	if err := run(".", *specFile, outputs{
		requirements: *requirementsFile,
		resources:    *resourcesFile,
		ts:           *tsFile,
		gates:        *gatesFile,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "gen-authz: %v\n", err)
		os.Exit(1)
	}
}

// outputs are the files run writes.
type outputs struct {
	requirements, resources, ts, gates string
}

// run generates from specFile into out. root is the module, whose
// handlers.Handler the gates implement.
func run(root, specFile string, out outputs) error {
	t, err := load(specFile)
	if err != nil {
		return err
	}
	requirements, err := emitRequirements(t)
	if err != nil {
		return err
	}
	resources, err := emitResources(t)
	if err != nil {
		return err
	}
	if err := write(map[string][]byte{
		out.requirements: requirements,
		out.resources:    resources,
		out.ts:           emitTypeScript(t),
	}); err != nil {
		return err
	}
	// The gates are generated last: reading handlers.Handler builds the
	// packages it imports, internal/rbac among them, from the files written
	// above.
	handler, err := loadHandler(root)
	if err != nil {
		return err
	}
	gates, err := emitGates(t, handler, handWritten)
	if err != nil {
		return err
	}
	if err := write(map[string][]byte{out.gates: gates}); err != nil {
		return err
	}
	fmt.Printf("gen-authz: %d operations, %d pseudo-operations, %d routes, %d hooks, %d hand-written methods\n", //nolint:forbidigo // generator output
		len(t.Operations), len(t.PseudoOperations), len(t.Routes), len(t.hooks()), len(handWritten),
	)
	return nil
}

func write(files map[string][]byte) error {
	for file, content := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil { //nolint:mnd // directory mode
			return fmt.Errorf("failed to create the directory of %s: %w", file, err)
		}
		if err := os.WriteFile(file, content, 0o644); err != nil { //nolint:gosec,mnd // generated sources are world-readable
			return fmt.Errorf("failed to write %s: %w", file, err)
		}
	}
	return nil
}
