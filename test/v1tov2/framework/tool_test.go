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
