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

//go:build e2e

// Package v1tov2_test upgrades a real OpenEverest v1 installation to v2
// with openeverest-v1-to-v2, on kind or k3d. TestMain builds the installation
// once (framework.DefaultInstallation), which writes rows to each database
// before backing it up, and records a baseline snapshot; the tests run
// phases of the tool against it.
//
// Run it with `make test-v1-to-v2-e2e`. See framework.Config for the
// environment variables, e.g. E2E_REUSE_CLUSTER=1 to iterate on a cluster
// that is already set up.
package v1tov2_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// The suite's shared state, which TestMain sets up.
//
//nolint:gochecknoglobals // TestMain can share it no other way.
var (
	cfg          *framework.Config
	cluster      *framework.Cluster
	installation *framework.Installation
	toolPath     string
	// baseline is the snapshot taken once the installation is ready, kept
	// in the artifacts. A phase is checked against a State it captures just
	// before it runs, not against the baseline: a pod that restarted on its
	// own since setup isn't the phase's doing.
	baseline *framework.Snapshot
)

// suiteTimeout bounds the whole run: the installation takes 15 to 25
// minutes on a fresh cluster.
const suiteTimeout = 100 * time.Minute

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	ctx, cancel := context.WithTimeout(context.Background(), suiteTimeout)
	defer cancel()
	cfg = framework.ConfigFromEnv()
	if err := cfg.CheckLane(); err != nil {
		framework.Logf("%v", err)
		return 1
	}
	if err := setUp(ctx); err != nil {
		framework.Logf("setting up the suite failed: %v", err)
		if cluster != nil {
			dumpDiagnostics(context.WithoutCancel(ctx), "setup")
		}
		tearDown(context.WithoutCancel(ctx))
		return 1
	}
	code := m.Run()
	if code == 0 && !framework.LaneRan() {
		framework.Logf("no test of lane %s ran: check E2E_LANE and E2E_RUN", cfg.SelectedLane())
		code = 1
	}
	if code != 0 {
		dumpDiagnostics(context.WithoutCancel(ctx), "failure")
	}
	tearDown(context.WithoutCancel(ctx))
	return code
}

func setUp(ctx context.Context) error {
	if cfg.Artifacts == "" {
		dir, err := os.MkdirTemp("", "v1tov2-e2e-")
		if err != nil {
			return fmt.Errorf("create the artifacts directory: %w", err)
		}
		cfg.Artifacts = dir
	}
	if err := os.MkdirAll(cfg.Artifacts, 0o750); err != nil {
		return fmt.Errorf("create the artifacts directory: %w", err)
	}
	framework.Logf("artifacts in %s; v1 %s installed with %s, profile %s",
		cfg.Artifacts, cfg.V1Version, cfg.Source, cfg.Profile,
	)

	toolErr := make(chan error, 1)
	go func() {
		toolPath = cfg.Tool
		if toolPath != "" {
			toolErr <- nil
			return
		}
		var err error
		toolPath, err = framework.BuildTool(ctx, cfg.RepoRoot, filepath.Join(cfg.Artifacts, "bin"))
		toolErr <- err
	}()

	var err error
	if cluster, err = framework.EnsureCluster(ctx, cfg); err != nil {
		return err
	}
	// The core of the checkout, which no registry has, for v2 to run.
	if cfg.CoreImages != "" {
		if err := cluster.LoadImages(ctx, cfg.CoreImages); err != nil {
			return fmt.Errorf("load the core's images: %w", err)
		}
	}
	installation = framework.NewInstallation(cfg)
	if err := installation.Setup(ctx, cluster, cfg); err != nil {
		return err
	}
	if err := takeBaseline(ctx); err != nil {
		return err
	}
	return <-toolErr
}

func takeBaseline(ctx context.Context) error {
	s, err := framework.TakeSnapshot(ctx, cluster, installation.Databases, installation.Rows)
	if err != nil {
		return err
	}
	baseline = s
	return s.Write(filepath.Join(cfg.Artifacts, "baseline.json"))
}

func tearDown(ctx context.Context) {
	if cluster == nil || cfg.KeepCluster {
		if cluster != nil {
			framework.Logf("keeping %s (context %s)", cluster, cluster.Context)
		}
		return
	}
	if err := cluster.Delete(ctx); err != nil {
		framework.Logf("delete %s: %v", cluster, err)
	}
}

// dumpDiagnostics writes the state of the cluster to the artifacts.
func dumpDiagnostics(ctx context.Context, name string) {
	dir := filepath.Join(cfg.Artifacts, "diagnostics-"+name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	dumps := map[string][]string{
		"pods.txt":   {"get", "pods", "-A", "-o", "wide"},
		"events.txt": {"get", "events", "-A", "--sort-by=.lastTimestamp"},
		"v1.yaml": {
			"get", "databaseclusters,databaseclusterbackups,databaseclusterrestores,backupstorages," +
				"monitoringconfigs,databaseengines", "-A", "-o", "yaml",
		},
		"percona.yaml": {"get", "pxc,psmdb,perconapgcluster", "-A", "-o", "yaml"},
		"olm.yaml":     {"get", "csv,subscriptions,installplans", "-A", "-o", "yaml"},
	}
	for file, args := range dumps {
		out, err := cluster.Kubectl(ctx, args...)
		if err != nil {
			out += "\n" + err.Error()
		}
		_ = os.WriteFile(filepath.Join(dir, file), []byte(out), 0o600)
	}
	var hooks strings.Builder
	namespaces := []string{framework.SystemNamespace}
	if installation != nil {
		namespaces = append(namespaces, installation.V1.DBNamespaces()...)
	}
	for _, ns := range namespaces {
		hooks.WriteString(framework.HookDiagnostics(ctx, cluster, ns))
	}
	_ = os.WriteFile(filepath.Join(dir, "hooks.txt"), []byte(hooks.String()), 0o600)
	framework.Logf("diagnostics in %s", dir)
}

// newTool returns the tool with a work directory of its own for the test.
func newTool(t *testing.T) *framework.Tool {
	t.Helper()
	dir := filepath.Join(cfg.Artifacts, "workdirs", t.Name())
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create the work directory: %v", err)
	}
	return &framework.Tool{Path: toolPath, Cluster: cluster, Workdir: dir, Args: cfg.ToolArgs, Index: cfg.Index, Charts: cfg.Charts}
}
