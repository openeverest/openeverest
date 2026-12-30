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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// collectorLog is the end of the log of PXC's binlog collector that exits
// on #100.
const collectorLog = `starting to process binlog with name binlog.000013
successfully wrote binlog file binlog.000013 to storage with name binlog_1797869526_000013_a0f9a8e32e423c98e5571460ac4dd49c
ERROR: collect binlog files: update timeline file: open /tmp/pitr-timeline: open /tmp/pitr-timeline: no such file or directory`

func TestDiffLeavesOutTheKnownCollectorRestart(t *testing.T) {
	t.Parallel()
	snapshot := func(engine Engine, restarts int32, container, log string) *Snapshot {
		return &Snapshot{Databases: map[string]*DatabaseSnapshot{"everest/db": {
			Engine: engine,
			Pods: map[string]PodID{"db-pitr-1": {
				UID: "pod", Restarts: restarts, LastContainer: container, LastLog: log,
				LastTermination: container + ": Error (exit 1) at 2026-12-22T22:16:31Z",
			}},
		}}}
	}
	for _, tc := range []struct {
		name           string
		engine         Engine
		container, log string
		known          bool
	}{
		{"#100", PXC, "pitr", collectorLog, true},
		{"another error", PXC, "pitr", "ERROR: collect binlog files: connection refused", false},
		{"no log", PXC, "pitr", "no log: exit status 1", false},
		{"another container", PXC, "pxc", collectorLog, false},
		{"another engine", PSMDB, "pitr", collectorLog, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := snapshot(tc.engine, 0, "", "")
			after := snapshot(tc.engine, 1, tc.container, tc.log)
			diffs := Diff(before, after, Kept{Pods: true})
			known := KnownRestarts(before, after)
			if tc.known {
				assert.Empty(t, diffs)
				want := "everest/db: pod db-pitr-1 restarted 1 times, " + PXCCollectorIssue + ": pitr: Error (exit 1) at 2026-12-22T22:16:31Z"
				assert.Equal(t, []string{want}, known)
				return
			}
			lines := strings.Split(tc.log, "\n")
			want := "everest/db: pod db-pitr-1 restarted 1 times; last: " + tc.container +
				": Error (exit 1) at 2026-12-22T22:16:31Z; its log ends: " + lines[len(lines)-1]
			assert.Equal(t, []string{want}, diffs)
			assert.Empty(t, known)
		})
	}
}
