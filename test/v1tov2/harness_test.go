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

package v1tov2_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// TestHarnessCatchesLostWrites checks the suite's own write checks on
// every database, where a phase would run: an earlier scenario's writers
// leave rows with the same sequence numbers, then two acknowledged writes
// in the middle of this scenario's are deleted. VerifyWrites must name
// exactly those two, which it can't if it reads another token's rows,
// checks only some rows, or if writers share a token.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestHarnessCatchesLostWrites(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneDefault)
	ctx := context.Background()
	dbs := installation.Databases
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))

	// writeAtLeast runs writers until each database acknowledged n writes.
	writeAtLeast := func(name string, n int) map[string]framework.WriterStats {
		ws := framework.StartWriters(ctx, cluster, dbs, name, time.Second)
		t.Cleanup(func() { ws.Stop() })
		for range n {
			require.NoError(t, ws.WaitWrites(ctx, 2*time.Minute))
		}
		return ws.Stop()
	}
	earlier := writeAtLeast(t.Name()+"Earlier", 8)
	require.NoError(t, framework.VerifyWrites(ctx, cluster, dbs, earlier), "a clean run")

	phase := writeAtLeast(t.Name(), 6)
	w := &framework.Workload{Cluster: cluster}
	want := make(map[string][]int, len(dbs))
	for _, d := range dbs {
		st := phase[d.Key()]
		require.NotEqual(t, earlier[d.Key()].Token, st.Token, "writers of two scenarios share a token")
		require.GreaterOrEqual(t, len(st.Acknowledged), 6, d.Key())
		lost := []int{st.Acknowledged[2], st.Acknowledged[3]}
		for _, seq := range lost {
			require.True(t, slices.Contains(earlier[d.Key()].Acknowledged, seq), "%s: the earlier writers have no row %d to mask the loss with", d.Key(), seq)
		}
		require.NoError(t, w.DeleteWrites(ctx, d, st.Token, lost...))
		want[d.Key()] = lost
	}

	err := framework.VerifyWrites(ctx, cluster, dbs, phase)
	require.Error(t, err, "VerifyWrites missed the lost writes")
	for _, d := range dbs {
		st := phase[d.Key()]
		assert.ErrorContains(t, err, fmt.Sprintf("%s lost 2 of %d acknowledged writes of %s: %v",
			d.Key(), len(st.Acknowledged), st.Token, want[d.Key()],
		))
	}
}
