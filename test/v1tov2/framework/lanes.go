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
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"testing"
)

// LaneDefault is the lane of the scenarios that run when E2E_LANE is empty:
// those that leave the installation as they found it, such as assess.
const LaneDefault = "default"

// LanePlanPrepare is the lane of plan and prepare, which leaves a prepared
// migration behind, and deletes the databases no provider release takes
// over yet.
const LanePlanPrepare = "plan-prepare"

// LaneSwitch is the lane of switch, run once after plan and prepare: it
// leaves v1 switched to v2.
const LaneSwitch = "switch"

// LaneSwitchInterrupted is the lane of switch crashed after each of its
// steps in turn, and resumed.
const LaneSwitchInterrupted = "switch-interrupted"

// LaneRollback is the lane of rollback, which switches and rolls back
// again and again, upgrades v1, and ends with a database adopted.
const LaneRollback = "rollback"

// Lanes are the lanes the suite knows, with what each runs. A phase PR adds
// its lane here, and a job (or matrix entry) passing it to
// v1-to-v2-e2e-run.yml.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var Lanes = map[string]string{
	LaneDefault:     "scenarios that leave v1 as they found it: assess",
	LanePlanPrepare: "plan and prepare, which leave a prepared migration behind",
	LaneSwitch:      "plan, prepare and switch, which leave v1 switched to v2",
	LaneSwitchInterrupted: "plan, prepare, and switch crashed after each step and resumed, " +
		"which leave v1 switched to v2",
	LaneRollback: "switch and rollback, which upgrade v1 and, once adopt exists, leave an adoption in progress",
}

// lanesRan counts the tests that ran in the selected lane.
//
//nolint:gochecknoglobals // shared by the tests of a run.
var lanesRan atomic.Int32

// SelectedLane returns the lane cfg selects, LaneDefault when none.
func (c *Config) SelectedLane() string {
	if c.Lane == "" {
		return LaneDefault
	}
	return c.Lane
}

// CheckLane fails on a lane the suite doesn't know, so that a mistyped lane
// can't pass with every test skipped.
func (c *Config) CheckLane() error {
	if _, ok := Lanes[c.SelectedLane()]; !ok {
		return fmt.Errorf("unknown lane %q (E2E_LANE); the lanes are %v", c.Lane, slices.Sorted(maps.Keys(Lanes)))
	}
	return nil
}

// Lane skips t unless cfg selects lane. Every test calls it first.
func Lane(tb testing.TB, cfg *Config, lane string) {
	tb.Helper()
	if _, ok := Lanes[lane]; !ok {
		tb.Fatalf("lane %q isn't in framework.Lanes", lane)
	}
	if cfg.SelectedLane() != lane {
		tb.Skipf("in lane %s, not %s (E2E_LANE)", lane, cfg.SelectedLane())
	}
	lanesRan.Add(1)
}

// LaneRan reports whether a test of the selected lane ran.
func LaneRan() bool {
	return lanesRan.Load() > 0
}
