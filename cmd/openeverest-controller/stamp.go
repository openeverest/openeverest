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

package main

import (
	"context"
	"fmt"

	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/controller/stamp"
)

// stampCoreCRDs writes the namespace the controller runs in on the core
// CRDs, and fails when another OpenEverest runs in the cluster. It runs
// before the manager starts, so no controller of a second OpenEverest ever
// runs. Like bootstrap, it needs the controller's namespace, which outside
// a cluster only POD_NAMESPACE gives: without it, the stamp is skipped.
func stampCoreCRDs(ctx context.Context, cfg *rest.Config) error {
	namespace, err := controllerNamespace(serviceAccountNamespaceFile)
	if err != nil {
		setupLog.Info("Skipping the stamp on the core CRDs: set POD_NAMESPACE to the namespace OpenEverest runs in",
			"reason", err.Error())
		return nil
	}
	names, err := stamp.CoreCRDs()
	if err != nil {
		return fmt.Errorf("list the core CRDs: %w", err)
	}
	// Uncached: the manager's cache does not run yet.
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create the stamp client: %w", err)
	}
	return (&stamp.Stamper{
		Client:    c,
		Namespace: namespace,
		CRDs:      names,
		Log:       ctrl.Log.WithName("stamp"),
	}).Run(ctx)
}
