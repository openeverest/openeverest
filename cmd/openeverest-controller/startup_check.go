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
	"time"

	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

// startupCheckTimeout bounds the reads of startupCheck.
const startupCheckTimeout = time.Minute

// upgrade.CheckV1 reads v1's operator Deployment and its Namespace, by name.
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get,resourceNames=everest-operator
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get,resourceNames=everest-system

// upgrade.CheckCRDs gets the core CRDs by name. The chart's
// openeverest-crd-reader ClusterRole lets every authenticated identity do
// so; this rule lets the controller do it without the chart, as
// config/test deploys it. TestCRDRuleNamesCoreCRDs keeps the names equal
// to upgrade.CoreCRDs.
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get,resourceNames=backupclasses.backup.openeverest.io;backupimports.backup.openeverest.io;backups.backup.openeverest.io;backupstorageclasses.backup.openeverest.io;backupstorages.backup.openeverest.io;clusterinstancepresets.core.openeverest.io;instancepresets.core.openeverest.io;instances.core.openeverest.io;monitoringbindings.monitoring.openeverest.io;monitoringclasses.monitoring.openeverest.io;monitoringdestinations.monitoring.openeverest.io;plugins.extensions.openeverest.io;providers.core.openeverest.io;restores.backup.openeverest.io

// runStartupCheck runs startupCheck with a client of its own, before the
// manager, and so any reconciler, webhook or server, exists. namespace is
// the controller's, or "" when it is unknown.
func runStartupCheck(cfg *rest.Config, namespace string) error {
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create the startup check's client: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), startupCheckTimeout)
	defer cancel()
	return startupCheck(ctx, c, namespace)
}

// startupCheck refuses starting the controller where it must not run:
//
//   - next to OpenEverest v1 (upgrade.CheckV1);
//   - on core CRDs older than it needs, or without them (upgrade.CheckCRDs).
//
// It covers installs that never render the chart against the cluster and
// skip its hooks, such as helm template piped to kubectl apply, helm
// upgrade --no-hooks, Flux, helm rollback, or Argo CD with hooks off. A
// read it may not make fails it too.
func startupCheck(ctx context.Context, r client.Reader, namespace string) error {
	if err := upgrade.CheckV1(ctx, r); err != nil {
		return err
	}
	return upgrade.CheckCRDs(ctx, r, namespace)
}
