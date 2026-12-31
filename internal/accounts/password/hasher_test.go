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

package password

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockingHasher blocks every call until release is closed, and records
// how many calls run at once.
type blockingHasher struct {
	release  chan struct{}
	started  chan struct{}
	running  atomic.Int32
	maxSeen  atomic.Int32
	finished atomic.Int32
}

func newBlockingHasher() *blockingHasher {
	return &blockingHasher{release: make(chan struct{}), started: make(chan struct{}, 100)}
}

func (h *blockingHasher) Hash(context.Context, string) (string, error) {
	h.run()
	return "hash", nil
}

func (h *blockingHasher) Verify(context.Context, string, string) (bool, bool, error) {
	h.run()
	return true, false, nil
}

func (h *blockingHasher) run() {
	n := h.running.Add(1)
	for {
		seen := h.maxSeen.Load()
		if n <= seen || h.maxSeen.CompareAndSwap(seen, n) {
			break
		}
	}
	h.started <- struct{}{}
	<-h.release
	h.running.Add(-1)
	h.finished.Add(1)
}

func TestLimiter(t *testing.T) {
	t.Parallel()
	next := newBlockingHasher()
	l := NewLimiter(next, 2, 20*time.Millisecond)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, _, err := l.Verify(context.Background(), "", "")
			errs <- err
		})
	}
	<-next.started
	<-next.started

	_, _, err := l.Verify(context.Background(), "", "")
	require.ErrorIs(t, err, ErrBusy, "the slots are full")
	_, err = l.Hash(context.Background(), "")
	require.ErrorIs(t, err, ErrBusy, "hashing shares the slots")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = l.Verify(ctx, "", "")
	require.ErrorIs(t, err, context.Canceled)

	close(next.release)
	wg.Wait()
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, int32(2), next.maxSeen.Load(), "no more than two at once")
	assert.Equal(t, int32(2), next.finished.Load(), "the refused calls never reached the hasher")

	h, err := l.Hash(context.Background(), "")
	require.NoError(t, err, "the slots are free again")
	assert.Equal(t, "hash", h)
}

func TestLimiterWaits(t *testing.T) {
	t.Parallel()
	next := newBlockingHasher()
	l := NewLimiter(next, 1, time.Minute)
	errs := make(chan error, 2)
	go func() {
		_, err := l.Hash(context.Background(), "")
		errs <- err
	}()
	<-next.started
	go func() {
		_, _, err := l.Verify(context.Background(), "", "")
		errs <- err
	}()
	// The second call waits for the slot the first one holds.
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, int32(1), next.running.Load())

	close(next.release)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, int32(1), next.maxSeen.Load())
	assert.Equal(t, int32(2), next.finished.Load())
}

func TestDummyHash(t *testing.T) {
	t.Parallel()
	dummy, err := DummyHash()
	require.NoError(t, err)
	again, err := DummyHash()
	require.NoError(t, err)
	assert.Equal(t, dummy, again, "it is computed once")

	p, err := parse(dummy)
	require.NoError(t, err)
	assert.Equal(t, Iterations, p.iterations, "it costs what a current hash costs")
	ok, _, err := Verify(dummy, "")
	require.NoError(t, err)
	assert.False(t, ok)
}
