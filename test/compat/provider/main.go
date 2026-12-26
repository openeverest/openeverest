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

// Command provider is the smallest provider provider-runtime runs: it
// manages no database. The compat e2e suite (test/compat) deploys it to see
// the startup gate of this checkout's provider-runtime hold it, let it start
// and keep it running against the core releases the suite installs. It
// links the contract version of this checkout, as every provider build
// links the one of the core it is built against.
package main

import (
	"flag"
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/openeverest/v2/provider-runtime/reconciler"
	"github.com/openeverest/openeverest/v2/provider-runtime/server"
)

// provider runs as the Provider it is named after and accepts and
// reconciles every Instance of it without doing anything.
type provider struct {
	controller.BaseProvider
}

func (*provider) Validate(controller.ValidationInput) controller.ValidationResult {
	return controller.ValidationResult{}
}

func (*provider) Sync(*controller.Context) error { return nil }

func (*provider) Status(*controller.Context) (controller.Status, error) {
	return controller.Ready(), nil
}

func (*provider) Cleanup(*controller.Context) error { return nil }

func main() {
	name := flag.String("name", "", "name of the Provider object this provider runs as")
	port := flag.Int("port", 8082, "port of the health server: /healthz and /readyz")
	flag.Parse()
	if *name == "" {
		fmt.Fprintln(os.Stderr, "--name is required")
		os.Exit(2)
	}

	ctx := ctrl.SetupSignalHandler()
	r, err := reconciler.New(ctx,
		&provider{BaseProvider: controller.BaseProvider{ProviderName: *name}},
		reconciler.WithServer(server.ServerConfig{Port: *port}),
		reconciler.WithMetrics("0"),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create the reconciler: %v\n", err)
		os.Exit(1)
	}
	if err := r.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "run the reconciler: %v\n", err)
		os.Exit(1)
	}
}
