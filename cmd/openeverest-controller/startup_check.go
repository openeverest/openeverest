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

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// startupCheckTimeout bounds the reads and the write of startupCheck.
const startupCheckTimeout = time.Minute

// upgrade.CheckV1 reads v1's operator Deployment and its Namespace, by name.
// upgrade.RecordOwner reads the controller's own Deployment, in its own
// namespace: the bootstrap Role (config/rbac/bootstrap_role.yaml) grants
// that, so the controller gets no cluster-wide rule on its Deployment.
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get,resourceNames=everest-operator
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get,resourceNames=everest-system

// upgrade.CheckCRDs gets the core CRDs by name. The chart's
// openeverest-crd-reader ClusterRole lets every authenticated identity do
// so; this rule lets the controller do it without the chart, as
// config/test deploys it. TestCRDRuleNamesCoreCRDs keeps the names equal
// to upgrade.CoreCRDs.
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get,resourceNames=backupclasses.backup.openeverest.io;backupimports.backup.openeverest.io;backups.backup.openeverest.io;backupstorageclasses.backup.openeverest.io;backupstorages.backup.openeverest.io;clusterinstancepresets.core.openeverest.io;instancepresets.core.openeverest.io;instances.core.openeverest.io;monitoringbindings.monitoring.openeverest.io;monitoringclasses.monitoring.openeverest.io;monitoringdestinations.monitoring.openeverest.io;plugins.extensions.openeverest.io;providers.core.openeverest.io;restores.backup.openeverest.io

// The release record, contract.ReleaseConfigMap, lives in the
// controller's namespace, and so do its grants: the bootstrap Role
// (config/rbac/bootstrap_role.yaml) creates it, which RBAC can't limit by
// name, and gets and updates it by name.

// startupConfig is what startupCheck needs besides the cluster.
type startupConfig struct {
	// target is the release of this controller, from upgrade.Running.
	target upgrade.Target
	// isRelease is false for a development build, which doesn't know its
	// upgrade path.
	isRelease bool
	// buildVersion is the controller's internal/version.Version, for logs.
	buildVersion string
	// namespace is the controller's, which holds the release record;
	// empty, the record is neither checked nor moved.
	namespace string
}

// newStartupConfig returns the startupConfig of this controller, built as
// internal/version.Version, running in namespace and acknowledging
// acknowledgedFrom.
func newStartupConfig(namespace, acknowledgedFrom string) startupConfig {
	target, isRelease := upgrade.Running(version.Version, acknowledgedFrom)
	return startupConfig{target: target, isRelease: isRelease, buildVersion: version.Version, namespace: namespace}
}

// runStartupCheck runs startupCheck with a client of its own, before the
// manager, and so any reconciler, webhook or server, exists.
func runStartupCheck(restConfig *rest.Config, cfg startupConfig) error {
	c, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create the startup check's client: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), startupCheckTimeout)
	defer cancel()
	return startupCheck(ctx, c, cfg)
}

// startupCheck refuses starting the controller where it must not run. It
// covers installs that never render the chart against the cluster and skip
// its hooks, such as helm template piped to kubectl apply, helm upgrade
// --no-hooks, Flux, helm rollback, or Argo CD with hooks off:
//
//   - next to OpenEverest v1 (upgrade.CheckV1);
//   - on core CRDs older than it needs, or without them (upgrade.CheckCRDs);
//   - over a release it can't upgrade in place, or a newer one, which the
//     release record in its namespace names (upgrade.CheckRecorded). Once
//     that passes, the record moves to this release, owned by the
//     controller's Deployment, so that helm uninstall takes it away. A
//     development build, which doesn't know its upgrade path, neither
//     checks nor moves it.
//
// A read it may not make fails it too. With the RollingUpdate strategy the
// pods of the release being replaced keep running while the new ones fail,
// so a refused upgrade is a stuck rollout, and the record keeps the
// release that runs.
func startupCheck(ctx context.Context, c client.Client, cfg startupConfig) error {
	if err := upgrade.CheckV1(ctx, c); err != nil {
		return err
	}
	if err := upgrade.CheckCRDs(ctx, c, cfg.namespace); err != nil {
		return err
	}
	switch {
	case !cfg.isRelease:
		setupLog.Info("Skipping the upgrade path check: a development build doesn't know its upgrade path",
			"version", cfg.buildVersion)
		return nil
	case cfg.namespace == "":
		setupLog.Info("Skipping the upgrade path check: set POD_NAMESPACE to the namespace OpenEverest runs in")
		return nil
	}
	recorded, err := upgrade.CheckRecorded(ctx, c, cfg.namespace, cfg.target)
	if err != nil {
		return err
	}
	owner, err := upgrade.RecordOwner(ctx, c, cfg.namespace, common.ControllerDeploymentName)
	if err != nil {
		return err
	}
	if recorded == cfg.target.Release && owner == nil {
		return nil
	}
	return upgrade.Record(ctx, c, cfg.namespace, cfg.target.Release, owner)
}
