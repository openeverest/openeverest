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

package framework

import (
	"context"
	"path/filepath"
)

// SeaweedFS is the S3 server the installation's backups go to: the one core's
// dev environment and UI e2e tests use, dev/resources/seaweedfs.yaml, which
// serves HTTPS with a self-signed certificate and creates its buckets.
const (
	S3Namespace = "seaweedfs"
	S3Endpoint  = "https://seaweedfs.seaweedfs.svc.cluster.local"
	S3AccessKey = "seaweedfsadmin"
	S3SecretKey = "seaweedfsadmin"
	S3Region    = "us-east-1"
)

// InstallS3 installs the S3 server.
func InstallS3(ctx context.Context, c *Cluster, repoRoot string) error {
	Logf("installing SeaweedFS")
	if _, err := c.Kubectl(ctx, "apply", "-f", filepath.Join(repoRoot, "dev", "resources", "seaweedfs.yaml")); err != nil {
		return err
	}
	_, err := c.Kubectl(ctx, "-n", S3Namespace, "rollout", "status", "deploy/seaweedfs", "--timeout=5m")
	return err
}

// PMM is the PMM 3 server databases are monitored with.
const (
	PMMNamespace    = "pmm"
	PMMChartRepo    = "https://percona.github.io/percona-helm-charts/"
	PMMChartVersion = "1.12.0"
	PMMURL          = "https://monitoring-service.pmm.svc.cluster.local"
	PMMUser         = "admin"
	PMMPassword     = "pmm-e2e-admin" //nolint:gosec // a test password.
)

// InstallPMM installs a PMM 3 server.
func InstallPMM(ctx context.Context, c *Cluster) error {
	Logf("installing PMM %s", PMMChartVersion)
	_, err := c.Helm(ctx, "upgrade", "--install", "pmm", "pmm",
		"--repo", PMMChartRepo, "--version", PMMChartVersion,
		"--namespace", PMMNamespace, "--create-namespace",
		"--set", "service.type=ClusterIP",
		"--set", "secret.pmm_password="+PMMPassword,
		"--set", "storage.size=2Gi",
		"--wait", "--timeout", "10m",
	)
	return err
}
