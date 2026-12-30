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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResultWhy(t *testing.T) {
	t.Parallel()
	blocked := &Result{
		ExitCode: 2,
		Stdout: `Database everest/psmdb-rs:
  ignored  NoMonitoringRelease: The database is monitored with MonitoringConfig pmm3.

Database everest/pxc-haproxy:
  blocker  NotReady: The database isn't ready: v1 reports it as error, and its PerconaXtraDBCluster is error.
           Remedy: Wait until it is ready, or fix it in v1, then run assess again.

Result: the upgrade is blocked (1 blocker, 1 warning; ignored: NoMonitoringRelease).`,
		Stderr: "Wrote the plan report to plan.json\nthe upgrade is blocked (1 blocker, 1 warning; ignored: NoMonitoringRelease)\n",
	}
	want := "  everest/pxc-haproxy: blocker  NotReady: The database isn't ready: v1 reports it as error, " +
		"and its PerconaXtraDBCluster is error.\n  the upgrade is blocked (1 blocker, 1 warning; ignored: NoMonitoringRelease)"
	assert.Equal(t, want, blocked.Why())

	refused := &Result{ExitCode: 2, Stderr: "Wrote the finalize report to finalize.json\nprecondition not met: finalize can't remove v1\n"}
	assert.Equal(t, "  precondition not met: finalize can't remove v1", refused.Why())
	assert.Empty(t, (&Result{Stdout: "blocker  X"}).Why())
}

func TestToolCommandArgs(t *testing.T) {
	t.Parallel()
	tool := &Tool{
		Cluster: &Cluster{Context: "k3d-e2e"},
		Workdir: "/work",
		Args:    []string{"--release", "everest"},
		Index:   "/hub/index.json",
		Charts:  "/hub/charts",
	}
	common := []string{"--release", "everest", "--context", "k3d-e2e", "--workdir", "/work"}
	source := []string{"--index", "/hub/index.json", "--charts", "/hub/charts"}
	// Every phase that chooses the provider releases reads the index and
	// the charts of the suite, run included: full-smoke migrates with it.
	for _, phase := range []string{"assess", "plan", "run"} {
		args := []string{phase, "--yes"}
		want := append(append(slices.Clone(args), source...), common...)
		assert.Equal(t, want, tool.commandArgs(args), phase)
		assert.Equal(t, []string{phase, "--yes"}, args, "%s: the caller's arguments changed", phase)
	}
	// The others refuse --index and --charts.
	for _, phase := range []string{"prepare", "switch", "adopt", "finalize", "rollback", "status"} {
		assert.Equal(t, append([]string{phase}, common...), tool.commandArgs([]string{phase}), phase)
	}

	// Without them, no phase gets them.
	live := &Tool{Cluster: tool.Cluster, Workdir: tool.Workdir, Args: tool.Args}
	assert.Equal(t, append([]string{"run"}, common...), live.commandArgs([]string{"run"}))
	// Each is passed on its own.
	charts := &Tool{Cluster: tool.Cluster, Workdir: tool.Workdir, Charts: "/hub/charts"}
	assert.Equal(t, []string{"plan", "--charts", "/hub/charts", "--context", "k3d-e2e", "--workdir", "/work"},
		charts.commandArgs([]string{"plan"}),
	)
}
