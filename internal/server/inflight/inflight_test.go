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

package inflight

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLimiter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		limit int
		// take is how many slots alice takes before the checked one.
		take    int
		wantOK  bool
		wantLen int
	}{
		{name: "below the limit", limit: 2, take: 1, wantOK: true, wantLen: 2},
		{name: "at the limit", limit: 2, take: 2, wantOK: false, wantLen: 2},
		{name: "limit below one acts as one", limit: 0, take: 1, wantOK: false, wantLen: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			l := New(tt.limit)
			for range tt.take {
				_, ok := l.Acquire("alice")
				require.True(t, ok)
			}
			_, ok := l.Acquire("alice")
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantLen, l.InFlight("alice"))

			_, ok = l.Acquire("bob")
			assert.True(t, ok, "another key has its own slots")
		})
	}
}

func TestLimiterRelease(t *testing.T) {
	t.Parallel()

	l := New(1)
	release, ok := l.Acquire("alice")
	require.True(t, ok)

	refused, ok := l.Acquire("alice")
	require.False(t, ok)
	refused()
	assert.Equal(t, 1, l.InFlight("alice"), "releasing a refused slot frees nothing")

	release()
	release()
	assert.Equal(t, 0, l.InFlight("alice"))
	assert.Equal(t, 0, l.Keys(), "a key without requests in flight is forgotten")

	_, ok = l.Acquire("alice")
	assert.True(t, ok)
}

func TestLimiterConcurrent(t *testing.T) {
	t.Parallel()

	const limit, callers = 3, 64
	l := New(limit)
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		peak    int
		current int
	)
	for range callers {
		wg.Go(func() {
			release, ok := l.Acquire("alice")
			if !ok {
				return
			}
			mu.Lock()
			current++
			peak = max(peak, current)
			mu.Unlock()

			mu.Lock()
			current--
			mu.Unlock()
			release()
		})
	}
	wg.Wait()

	assert.LessOrEqual(t, peak, limit)
	assert.Equal(t, 0, l.Keys())
}
