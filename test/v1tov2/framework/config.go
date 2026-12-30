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

// Package framework is the e2e suite of openeverest-v1-to-v2: it builds a real
// OpenEverest v1 installation on kind or k3d, puts data in its databases,
// records what the upgrade must keep, and checks it was kept.
//
// It has three layers, which scenarios compose:
//
//   - fixtures build the installation: the cluster (cluster.go), v1 with
//     everestctl or Helm (v1.go), SeaweedFS and PMM (deps.go), and the v1
//     objects a v1 user creates through the v1 API (installation.go,
//     databases.go, v1api.go);
//   - the workload writes and reads rows through each database's client
//     endpoint with the v1 credentials (workload.go), and writers do so in
//     the background while a phase runs (writer.go);
//   - checks record what identifies each database (snapshot.go) and every
//     object of the cluster (objects.go), and compare them before and after
//     a phase (checks.go, state.go).
//
// The tool under test is built from the repository and run as a binary
// (tool.go), so that its exit status is tested too. Lanes (lanes.go) select
// the scenarios a run executes.
package framework

import (
	"os"
	"path/filepath"
	"strings"
)

// DefaultCoreChartVersion is the published OpenEverest chart the suite
// migrates into without E2E_CORE_CHART: the latest v2 release.
const DefaultCoreChartVersion = "2.0.0-alpha.2"

// Config is how a run of the suite is set up, from the environment.
type Config struct {
	// Cluster is the name of the cluster. E2E_CLUSTER, by default
	// v1tov2-e2e.
	Cluster string
	// ClusterProvider makes the cluster. E2E_CLUSTER_PROVIDER, k3d (the
	// default) or kind.
	ClusterProvider Provider
	// ReuseCluster reuses the cluster when it exists, and what's installed
	// on it: every fixture is idempotent. E2E_REUSE_CLUSTER=1.
	ReuseCluster bool
	// KeepCluster keeps the cluster at the end of the run. E2E_KEEP_CLUSTER=1,
	// and implied by E2E_REUSE_CLUSTER.
	KeepCluster bool
	// K3dArgs are extra arguments of `k3d cluster create` or `kind create
	// cluster`, e.g. a registry mirror. E2E_K3D_ARGS, space-separated.
	K3dArgs []string
	// V1Version is the v1 release to install. E2E_V1_VERSION, by default
	// 1.17.1.
	V1Version string
	// Source is how v1 is installed. E2E_SOURCE, everestctl (the default)
	// or helm.
	Source Source
	// Profile is the installation to build. E2E_PROFILE: smoke, one
	// database of each engine; or full (the default), the whole matrix of
	// DefaultInstallation.
	Profile Profile
	// PMM installs a PMM 3 server and monitors databases with it. E2E_PMM,
	// on unless set to 0.
	PMM bool
	// Lane selects scenarios that only run in their own lane, such as
	// fault injection or phases that change v1 for good. E2E_LANE; empty
	// runs the default scenarios. Each such scenario skips unless its lane
	// is selected.
	Lane string
	// Index is the Plugin Hub index the tool reads, --index of the phases
	// that take it: assess, plan and run. E2E_INDEX; empty reads the live
	// index.
	Index string
	// IndexLive says that Index is a copy of the live index, which CI
	// downloads once for all its lanes, rather than one pinned to a Hub
	// commit: tests then expect what the live index may change, as they do
	// with no Index. E2E_INDEX_LIVE=1.
	IndexLive bool
	// Charts is the directory of provider charts the tool reads, --charts
	// of the phases that take --index. E2E_CHARTS; empty pulls them from
	// their registry.
	Charts string
	// CoreChart is the OpenEverest chart plan installs, an archive or a
	// directory: the checkout's (make v1-to-v2-e2e-core), which a tool
	// built from the checkout must migrate into. E2E_CORE_CHART; empty
	// downloads the release CoreChartVersion names.
	CoreChart string
	// CoreChartVersion is the published OpenEverest chart plan installs
	// when CoreChart is empty. E2E_CORE_CHART_VERSION, by default
	// DefaultCoreChartVersion.
	CoreChartVersion string
	// CoreImages is an archive of images, as docker save writes it, that
	// the suite loads into the cluster once it exists: the images of
	// CoreChart, which no registry has. E2E_CORE_IMAGES.
	CoreImages string
	// Tool is the openeverest-v1-to-v2 binary to test. E2E_TOOL; when empty, the
	// suite builds it from the repository.
	Tool string
	// ToolArgs are arguments of every run of the tool, e.g. --release.
	// E2E_TOOL_ARGS, space-separated. Not --index or --charts, which only
	// some phases take: Index and Charts are those.
	ToolArgs []string
	// Artifacts is the directory the suite writes reports and the tool's
	// work directories to. E2E_ARTIFACTS, by default a temporary directory.
	Artifacts string
	// RepoRoot is the root of the repository, to build the tool from.
	RepoRoot string
}

// ConfigFromEnv reads the Config from the environment.
func ConfigFromEnv() *Config {
	c := &Config{
		Cluster:          env("E2E_CLUSTER", "v1tov2-e2e"),
		ClusterProvider:  Provider(env("E2E_CLUSTER_PROVIDER", string(ProviderK3d))),
		ReuseCluster:     os.Getenv("E2E_REUSE_CLUSTER") == "1",
		KeepCluster:      os.Getenv("E2E_KEEP_CLUSTER") == "1",
		K3dArgs:          strings.Fields(os.Getenv("E2E_K3D_ARGS")),
		V1Version:        env("E2E_V1_VERSION", "1.17.1"),
		Source:           Source(env("E2E_SOURCE", string(SourceEverestctl))),
		Profile:          Profile(env("E2E_PROFILE", string(ProfileFull))),
		PMM:              os.Getenv("E2E_PMM") != "0",
		Lane:             os.Getenv("E2E_LANE"),
		Index:            os.Getenv("E2E_INDEX"),
		IndexLive:        os.Getenv("E2E_INDEX_LIVE") == "1",
		Charts:           os.Getenv("E2E_CHARTS"),
		CoreChart:        os.Getenv("E2E_CORE_CHART"),
		CoreChartVersion: env("E2E_CORE_CHART_VERSION", DefaultCoreChartVersion),
		CoreImages:       os.Getenv("E2E_CORE_IMAGES"),
		Tool:             os.Getenv("E2E_TOOL"),
		ToolArgs:         strings.Fields(os.Getenv("E2E_TOOL_ARGS")),
		Artifacts:        os.Getenv("E2E_ARTIFACTS"),
	}
	if c.ReuseCluster {
		c.KeepCluster = true
	}
	if wd, err := os.Getwd(); err == nil {
		c.RepoRoot = findRepoRoot(wd)
	}
	return c
}

// LiveIndex reports whether the tool reads the live Plugin Hub index, or
// a copy of it: no Index, or IndexLive.
func (c *Config) LiveIndex() bool {
	return c.Index == "" || c.IndexLive
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func findRepoRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return dir
		}
	}
}
