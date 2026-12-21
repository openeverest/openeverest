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

package state

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
)

func leaseClient(t *testing.T) (client.Client, string) { //nolint:ireturn // the client interface is what tests use
	t.Helper()
	c := kubetest.Client(t, kubetest.Config(t))
	return c, kubetest.Namespace(t, c)
}

func TestLeaseTakeAndRelease(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, actx, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-a/1/x"})
	require.NoError(t, err)
	require.NoError(t, actx.Err())

	_, _, err = AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y"})
	require.ErrorIs(t, err, ErrLocked)
	var locked *LockedError
	require.ErrorAs(t, err, &locked)
	assert.Equal(t, "host-a/1/x", locked.Holder)
	assert.Contains(t, err.Error(), "host-a/1/x since")
	assert.Contains(t, err.Error(), "pass --break-lock")

	info, err := ReadLease(t.Context(), c, ns, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "host-a/1/x", info.Holder)
	assert.True(t, info.Live)

	require.NoError(t, a.Release(t.Context()))
	require.NoError(t, a.Release(t.Context()), "releasing twice is harmless")
	require.Error(t, actx.Err(), "the lease's context ends with it")

	info, err = ReadLease(t.Context(), c, ns, time.Now())
	require.NoError(t, err)
	assert.Empty(t, info.Holder)

	b, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y"})
	require.NoError(t, err, "a released lease is free")
	require.NoError(t, b.Release(t.Context()))
}

func TestLeaseExpired(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	now := time.Now()
	_, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{
		Holder: "dead/1/x", Duration: 2 * time.Second, Renew: time.Hour, Now: func() time.Time { return now.Add(-2 * time.Minute) },
	})
	require.NoError(t, err)

	var waited time.Duration
	start := time.Now()
	b, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{
		Holder: "host-b/2/y", Observe: 100 * time.Millisecond,
		OnWait: func(holder string, wait time.Duration) {
			assert.Equal(t, "dead/1/x", holder)
			waited = wait
		},
	})
	require.NoError(t, err, "a lease not renewed within its duration is free")
	assert.Equal(t, 2*time.Second, waited)
	assert.GreaterOrEqual(t, time.Since(start), 2*time.Second, "made sure on its own clock that it expired")
	assert.Empty(t, b.Broken, "taking an expired lease breaks nothing")
	require.NoError(t, b.Release(t.Context()))

	lease := &coordinationv1.Lease{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: LeaseName}, lease))
	assert.Equal(t, int32(1), ptr.Deref(lease.Spec.LeaseTransitions, 0))
}

func TestLeaseBreak(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	_, actx, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-a/1/x", Renew: 100 * time.Millisecond})
	require.NoError(t, err)

	b, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y", Break: true})
	require.NoError(t, err)
	assert.Equal(t, "host-a/1/x", b.Broken)

	// The run that lost the lease notices at its next renewal, and its
	// context ends, so that its current step fails.
	select {
	case <-actx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the context of the run that lost the lease didn't end")
	}
	require.ErrorIs(t, context.Cause(actx), ErrLockLost)
	require.NotErrorIs(t, context.Cause(actx), ErrLocked, "losing the lock mid-phase isn't a refusal")
	assert.Contains(t, context.Cause(actx).Error(), "lost the migration lock")
	require.NoError(t, b.Release(t.Context()))
}

func TestLeaseRenews(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, actx, err := AcquireLease(t.Context(), c, ns, LeaseOptions{
		Holder: "host-a/1/x", Duration: 2 * time.Second, Renew: 200 * time.Millisecond,
	})
	require.NoError(t, err)
	time.Sleep(3 * time.Second)
	require.NoError(t, actx.Err())
	_, _, err = AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y"})
	require.ErrorIs(t, err, ErrLocked, "renewed past its first duration")
	require.NoError(t, a.Release(t.Context()))
}

// A lease whose RenewTime is in the past by its holder's clock, but whose
// holder keeps renewing it, isn't taken: clocks may differ.
func TestLeaseSkewedClock(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{
		Holder: "skewed/1/x", Duration: 2 * time.Second, Renew: 300 * time.Millisecond,
		Now: func() time.Time { return time.Now().Add(-time.Hour) },
	})
	require.NoError(t, err)
	_, _, err = AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y", Observe: 100 * time.Millisecond})
	require.ErrorIs(t, err, ErrLocked)
	require.NoError(t, a.Valid())
	require.NoError(t, a.Release(t.Context()))
}

func TestLeaseValid(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, actx, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-a/1/x", Renew: 100 * time.Millisecond})
	require.NoError(t, err)
	require.NoError(t, a.Valid())
	b, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-b/2/y", Break: true})
	require.NoError(t, err)
	<-actx.Done()
	require.ErrorIs(t, a.Valid(), ErrLockLost, "the fence closes once the lock is lost")
	require.NoError(t, b.Release(t.Context()))
}

// A renewal that fails is retried until shortly before the lease expires.
func TestLeaseRenewalRetried(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	fc := &flakyClient{Client: c}
	a, actx, err := AcquireLease(t.Context(), fc, ns, LeaseOptions{
		Holder: "host-a/1/x", Duration: 3 * time.Second, Renew: 200 * time.Millisecond, Observe: 100 * time.Millisecond,
	})
	require.NoError(t, err)
	fc.failures.Store(3)
	time.Sleep(1500 * time.Millisecond)
	require.NoError(t, actx.Err(), "a few failed renewals don't lose the lock")
	require.NoError(t, a.Valid())
	assert.Zero(t, fc.failures.Load())
	require.NoError(t, a.Release(t.Context()))
}

// flakyClient fails the next failures updates.
type flakyClient struct {
	client.Client

	failures atomic.Int32
}

func (f *flakyClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if f.failures.Load() > 0 {
		f.failures.Add(-1)
		return errors.New("connection refused")
	}
	return f.Client.Update(ctx, obj, opts...)
}

// Valid closes the fence once the lease wasn't renewed within its
// duration, even before the renewal that would find it lost.
func TestLeaseValidExpires(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-a/1/x", Duration: time.Second, Renew: time.Hour})
	require.NoError(t, err)
	require.NoError(t, a.Valid())
	time.Sleep(1200 * time.Millisecond)
	require.ErrorIs(t, a.Valid(), ErrLockLost, "not renewed within its duration")
	assert.Contains(t, a.Valid().Error(), "not renewed for")
	require.NoError(t, a.Release(t.Context()))
}

// The monotonic clock stops while the machine is suspended; the wall clock
// doesn't, so Valid counts the time asleep.
func TestLeaseValidAfterSuspend(t *testing.T) {
	t.Parallel()
	c, ns := leaseClient(t)

	a, _, err := AcquireLease(t.Context(), c, ns, LeaseOptions{Holder: "host-a/1/x", Renew: time.Hour})
	require.NoError(t, err)
	require.NoError(t, a.Valid())
	// As after two minutes of suspend: the wall clock moved on, the
	// monotonic one didn't.
	a.mu.Lock()
	a.renewedWall = a.renewedWall.Add(-2 * time.Minute)
	a.mu.Unlock()
	require.ErrorIs(t, a.Valid(), ErrLockLost)
	require.NoError(t, a.Release(t.Context()))
}
