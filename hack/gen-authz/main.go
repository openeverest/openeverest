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
// x-everest-authz extensions of api/openapi/http-api.yaml (spec 013 §4.10):
//
//   - pkg/rbac/requirements.gen.go, the table the server enforces and
//     answers self-access reviews with;
//   - pkg/rbac/resources.gen.go, the resource names, as gen-rbac-resources
//     generated them;
//   - ui/api/authz.gen.ts, the operations a review may ask about, their
//     params, and a helper that builds the params from a rendered object.
//
// It fails on an operation without x-everest-authz, so no operation is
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
	requirementsFile := flag.String("requirements", "pkg/rbac/requirements.gen.go", "the Go requirements table to write")
	resourcesFile := flag.String("resources", "pkg/rbac/resources.gen.go", "the Go resource names to write")
	tsFile := flag.String("ts", "ui/api/authz.gen.ts", "the TypeScript operations and helper to write")
	flag.Parse()

	if err := run(*specFile, *requirementsFile, *resourcesFile, *tsFile); err != nil {
		fmt.Fprintf(os.Stderr, "gen-authz: %v\n", err)
		os.Exit(1)
	}
}

func run(specFile, requirementsFile, resourcesFile, tsFile string) error {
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
	for file, content := range map[string][]byte{
		requirementsFile: requirements,
		resourcesFile:    resources,
		tsFile:           emitTypeScript(t),
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil { //nolint:mnd // directory mode
			return fmt.Errorf("failed to create the directory of %s: %w", file, err)
		}
		if err := os.WriteFile(file, content, 0o644); err != nil { //nolint:gosec,mnd // generated sources are world-readable
			return fmt.Errorf("failed to write %s: %w", file, err)
		}
	}
	fmt.Printf("gen-authz: %d operations, %d pseudo-operations, %d routes, %d hooks\n", //nolint:forbidigo // generator output
		len(t.Operations), len(t.PseudoOperations), len(t.Routes), len(t.hooks()),
	)
	return nil
}
