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

package steps

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseFaults(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in      string
		want    Faults
		wantErr string
	}{
		{in: ""},
		{in: "crash-after:switch/remove-olm", want: Faults{{Mode: CrashAfter, Pattern: "switch/remove-olm", N: 1}}},
		{in: "fail-before:adopt/*/*/handover", want: Faults{{Mode: FailBefore, Pattern: "adopt/*/*/handover", N: 1}}},
		{
			in: "crash-mid:switch/owner-audit:3, crash-after:prepare/*",
			want: Faults{
				{Mode: CrashMid, Pattern: "switch/owner-audit", N: 3},
				{Mode: CrashAfter, Pattern: "prepare/*", N: 1},
			},
		},
		{in: "crash-mid:switch/x", want: Faults{{Mode: CrashMid, Pattern: "switch/x", N: 1}}},
		{in: "explode:switch/x", wantErr: "the mode must be"},
		{in: "crash-after", wantErr: "want <mode>:<pattern>"},
		{in: "crash-after:switch/x:2", wantErr: "only crash-mid takes a count"},
		{in: "crash-mid:switch/x:0", wantErr: "positive integer"},
		{in: "crash-mid:switch/[", wantErr: "syntax error in pattern"},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := ParseFaults(tc.in)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFaultsMatch(t *testing.T) {
	t.Parallel()

	fs, err := ParseFaults("fail-before:adopt/*/*/handover,crash-after:switch/remove-olm,crash-mid:switch/*:2")
	require.NoError(t, err)
	assert.True(t, fs.FailBefore("adopt/db-a/orders/handover"))
	assert.False(t, fs.FailBefore("adopt/db-a/orders/wait-ready"))
	assert.True(t, fs.CrashAfter("switch/remove-olm"))
	assert.False(t, fs.CrashAfter("switch/remove-olm-later"))
	assert.Equal(t, 2, fs.CrashMid("switch/detach"))
	assert.Equal(t, 0, fs.CrashMid("adopt/db-a/orders/handover"))
	assert.False(t, fs.CrashAfter(""), "no step, no fault")
	assert.Equal(t, "fail-before:adopt/*/*/handover,crash-after:switch/remove-olm,crash-mid:switch/*:2", fs.String())
}
