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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// LeaseName is the name of the Lease that keeps two runs of the tool from
// changing one cluster at once, in the system namespace.
const LeaseName = "everest-v1-to-v2"

// Defaults of LeaseOptions.
const (
	DefaultLeaseDuration = 60 * time.Second
	DefaultLeaseRenew    = 20 * time.Second
)

// ErrLocked is the error of AcquireLease when another run holds the lock.
var ErrLocked = errors.New("another run holds the migration lock")

// ErrLockLost is the cause of the cancellation of the context of a run
// that lost the lock while it ran, and the error of Lease.Valid then.
var ErrLockLost = errors.New("lost the migration lock")

// defaultObserve is how often a lease that seems expired is read again,
// and how often a failed renewal is retried.
const defaultObserve = 2 * time.Second

// LockedError says which run holds the lock.
type LockedError struct {
	Holder  string
	Since   time.Time
	Renewed time.Time
	now     time.Time
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("%s: %s since %s (renewed %s ago). If that run is dead, pass --break-lock",
		ErrLocked, e.Holder, e.Since.UTC().Format("15:04:05 UTC"), e.now.Sub(e.Renewed).Round(time.Second),
	)
}

// Unwrap returns ErrLocked.
func (e *LockedError) Unwrap() error { return ErrLocked }

// LeaseOptions configure AcquireLease.
type LeaseOptions struct {
	// Holder names this run; by default Host() and a random suffix.
	Holder string
	// Break takes the lease over from a live holder.
	Break bool
	// Duration is how long the lease lasts unless renewed, and Renew how
	// often it is renewed.
	Duration time.Duration
	Renew    time.Duration
	// Now returns the time written to the lease; time.Now by default.
	// Expiry is judged on the local monotonic clock, never on it.
	Now func() time.Time
	// Observe is how often a lease that seems expired is read again while
	// AcquireLease makes sure it is, and how often a failed renewal is
	// retried; 2s by default.
	Observe time.Duration
	// OnWait, if set, is called when AcquireLease waits to make sure that
	// a lease that seems expired is: with its holder and the longest wait.
	OnWait func(holder string, wait time.Duration)
}

// Lease is the lock a run holds.
type Lease struct {
	c      client.Client
	key    types.NamespacedName
	holder string
	opts   LeaseOptions
	cancel context.CancelCauseFunc
	done   chan struct{}
	once   sync.Once
	// Broken is the holder this run took the lease over from, if any.
	Broken string

	mu sync.Mutex
	// renewed is when the request that last took or renewed the lease was
	// sent, with the monotonic clock reading time.Now gives it; renewedWall
	// is the same time on the wall clock alone, which, unlike the monotonic
	// clock, goes on while the machine is suspended.
	renewed     time.Time
	renewedWall time.Time
	// lost is why the lease was lost, nil while it is held.
	lost error
}

// AcquireLease takes the lock of the migration, the Lease LeaseName in
// namespace, and renews it until Release. It returns a context derived from
// ctx that is cancelled when a renewal fails, so that the step running then
// fails. An error that wraps ErrLocked means another run holds the lease.
func AcquireLease(ctx context.Context, c client.Client, namespace string, opts LeaseOptions) (*Lease, context.Context, error) {
	if opts.Duration == 0 {
		opts.Duration = DefaultLeaseDuration
	}
	if opts.Renew == 0 {
		opts.Renew = DefaultLeaseRenew
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Observe == 0 {
		opts.Observe = defaultObserve
	}
	if opts.Holder == "" {
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		opts.Holder = Host() + "/" + hex.EncodeToString(b)
	}
	l := &Lease{
		c:      c,
		key:    types.NamespacedName{Namespace: namespace, Name: LeaseName},
		holder: opts.Holder,
		opts:   opts,
		done:   make(chan struct{}),
	}
	if err := l.take(ctx); err != nil {
		return nil, nil, err
	}
	lctx, cancel := context.WithCancelCause(ctx)
	l.cancel = cancel
	go l.renewLoop(lctx)
	return l, lctx, nil
}

// Holder returns the identity this run holds the lease as.
func (l *Lease) Holder() string { return l.holder }

// Valid returns nil while this run holds the lease, and an error wrapping
// ErrLockLost once it lost it, or once it wasn't renewed within its
// duration on the local clock, when another run may have taken it. The
// tool's transport refuses every write but the Lease's then: the fence.
func (l *Lease) Valid() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lost != nil {
		return l.lost
	}
	// The larger of the two clocks: the monotonic one is immune to clock
	// steps, the wall one counts the time the machine was suspended.
	since := max(time.Since(l.renewed), time.Now().Round(0).Sub(l.renewedWall))
	if since > l.opts.Duration {
		return fmt.Errorf("%w: not renewed for %s", ErrLockLost, since.Round(time.Second))
	}
	return nil
}

// Release stops renewing the lease and gives it up, so that the next run
// needn't wait for it to expire. Calling it again does nothing.
func (l *Lease) Release(ctx context.Context) error {
	var err error
	l.once.Do(func() {
		l.cancel(nil)
		<-l.done
		lease := &coordinationv1.Lease{}
		if gerr := l.c.Get(ctx, l.key, lease); gerr != nil {
			err = fmt.Errorf("read the Lease %s: %w", l.key, gerr)
			return
		}
		if ptr.Deref(lease.Spec.HolderIdentity, "") != l.holder {
			return
		}
		lease.Spec.HolderIdentity = nil
		lease.Spec.RenewTime = nil
		if uerr := l.c.Update(ctx, lease); uerr != nil {
			err = fmt.Errorf("release the Lease %s: %w", l.key, uerr)
		}
	})
	return err
}

func (l *Lease) take(ctx context.Context) error {
	lease := &coordinationv1.Lease{}
	err := l.c.Get(ctx, l.key, lease)
	if apierrors.IsNotFound(err) {
		return l.create(ctx)
	}
	if err != nil {
		return fmt.Errorf("read the Lease %s: %w", l.key, err)
	}
	holder := ptr.Deref(lease.Spec.HolderIdentity, "")
	if err := l.check(lease, holder); err != nil {
		return err
	}
	if holder != "" && holder != l.holder && !l.opts.Break {
		// It seems expired, by its holder's clock and ours. The clocks may
		// differ, so make sure, as client-go's leader election does: it is
		// expired once it stays unchanged for its duration on our clock.
		if lease, err = l.observe(ctx, lease, holder); err != nil {
			return err
		}
		if lease == nil {
			return l.create(ctx)
		}
		holder = ptr.Deref(lease.Spec.HolderIdentity, "")
	}
	transitions := ptr.Deref(lease.Spec.LeaseTransitions, 0)
	if holder != l.holder {
		transitions++
	}
	now := metav1.NewMicroTime(l.opts.Now())
	lease.Spec = l.spec(now, transitions)
	sent := time.Now()
	if err := l.c.Update(ctx, lease); err != nil {
		if apierrors.IsConflict(err) {
			return fmt.Errorf("%w: another run took the Lease %s at the same time", ErrLocked, l.key)
		}
		return fmt.Errorf("take the Lease %s: %w", l.key, err)
	}
	l.setRenewed(sent)
	return nil
}

// setRenewed records that the lease was taken or renewed by a request sent
// at sent. Counting from before the request errs on the safe side.
func (l *Lease) setRenewed(sent time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.renewed, l.renewedWall = sent, sent.Round(0)
}

// observe reads lease again until it stays unchanged for its duration on
// the local clock, and returns it then; nil if it was deleted. It returns a
// LockedError if its holder renews it meanwhile.
func (l *Lease) observe(ctx context.Context, lease *coordinationv1.Lease, holder string) (*coordinationv1.Lease, error) {
	wait := time.Duration(ptr.Deref(lease.Spec.LeaseDurationSeconds, 0)) * time.Second
	if wait <= 0 {
		wait = l.opts.Duration
	}
	if l.opts.OnWait != nil {
		l.opts.OnWait(holder, wait)
	}
	start := time.Now()
	t := time.NewTicker(l.opts.Observe)
	defer t.Stop()
	for time.Since(start) < wait {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for the Lease %s to expire: %w", l.key, context.Cause(ctx))
		case <-t.C:
		}
		cur := &coordinationv1.Lease{}
		if err := l.c.Get(ctx, l.key, cur); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil //nolint:nilnil // deleted: there is no lease to take over.
			}
			return nil, fmt.Errorf("read the Lease %s: %w", l.key, err)
		}
		if cur.ResourceVersion == lease.ResourceVersion {
			continue
		}
		if h := ptr.Deref(cur.Spec.HolderIdentity, ""); h != "" && h != l.holder {
			return nil, l.locked(cur, h)
		}
		return cur, nil // released
	}
	return lease, nil
}

func (l *Lease) create(ctx context.Context) error {
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: l.key.Namespace,
			Name:      l.key.Name,
			Labels:    map[string]string{ManagedByLabel: ManagedBy},
		},
		Spec: l.spec(metav1.NewMicroTime(l.opts.Now()), 0),
	}
	sent := time.Now()
	if err := l.c.Create(ctx, lease); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return l.take(ctx)
		}
		return fmt.Errorf("create the Lease %s: %w", l.key, err)
	}
	l.setRenewed(sent)
	return nil
}

// check returns a LockedError when another live run holds lease, unless
// the lock is to be broken.
func (l *Lease) check(lease *coordinationv1.Lease, holder string) error {
	if holder == "" || holder == l.holder || !live(lease, l.opts.Now()) {
		return nil
	}
	if l.opts.Break {
		l.Broken = holder
		return nil
	}
	return l.locked(lease, holder)
}

func (l *Lease) locked(lease *coordinationv1.Lease, holder string) *LockedError {
	e := &LockedError{Holder: holder, now: l.opts.Now()}
	if lease.Spec.AcquireTime != nil {
		e.Since = lease.Spec.AcquireTime.Time
	}
	if lease.Spec.RenewTime != nil {
		e.Renewed = lease.Spec.RenewTime.Time
	}
	return e
}

func (l *Lease) spec(now metav1.MicroTime, transitions int32) coordinationv1.LeaseSpec {
	return coordinationv1.LeaseSpec{
		HolderIdentity:       new(l.holder),
		LeaseDurationSeconds: new(int32(min(l.opts.Duration/time.Second, math.MaxInt32))), //nolint:gosec // bounded above.
		AcquireTime:          &now,
		RenewTime:            &now,
		LeaseTransitions:     new(transitions),
	}
}

func (l *Lease) renewLoop(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.opts.Renew)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := l.renewWithRetry(ctx); err != nil {
				if ctx.Err() == nil {
					l.lose(err)
				}
				return
			}
		}
	}
}

// errTakenOver is the error of renew when another run holds the lease.
var errTakenOver = errors.New("taken over")

// renewWithRetry renews the lease, retrying a failed renewal until shortly
// before the lease would expire, but for one another run took over.
func (l *Lease) renewWithRetry(ctx context.Context) error {
	l.mu.Lock()
	deadline := l.renewed.Add(l.opts.Duration - l.opts.Observe)
	l.mu.Unlock()
	for {
		sent := time.Now()
		err := l.renew(ctx)
		if err == nil {
			l.setRenewed(sent)
			return nil
		}
		if errors.Is(err, errTakenOver) || !time.Now().Add(l.opts.Observe).Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.opts.Observe):
		}
	}
}

func (l *Lease) lose(err error) {
	l.mu.Lock()
	l.lost = fmt.Errorf("%w: %w", ErrLockLost, err)
	lost := l.lost
	l.mu.Unlock()
	l.cancel(lost)
}

func (l *Lease) renew(ctx context.Context) error {
	lease := &coordinationv1.Lease{}
	if err := l.c.Get(ctx, l.key, lease); err != nil {
		return fmt.Errorf("read the Lease %s: %w", l.key, err)
	}
	if holder := ptr.Deref(lease.Spec.HolderIdentity, ""); holder != l.holder {
		return fmt.Errorf("%w: the Lease %s is held by %s now", errTakenOver, l.key, holder)
	}
	renewed := metav1.NewMicroTime(l.opts.Now())
	lease.Spec.RenewTime = &renewed
	if err := l.c.Update(ctx, lease); err != nil {
		return fmt.Errorf("renew the Lease %s: %w", l.key, err)
	}
	return nil
}

// live reports whether lease was renewed within its duration.
func live(lease *coordinationv1.Lease, now time.Time) bool {
	if lease.Spec.RenewTime == nil {
		return false
	}
	d := time.Duration(ptr.Deref(lease.Spec.LeaseDurationSeconds, 0)) * time.Second
	return now.Before(lease.Spec.RenewTime.Add(d))
}

// LeaseInfo is who holds the lock, for status.
type LeaseInfo struct {
	Holder  string    `json:"holder,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	Renewed time.Time `json:"renewed,omitzero"`
	Live    bool      `json:"live"`
}

// ReadLease returns who holds the lock in namespace; a zero LeaseInfo when
// nobody does.
func ReadLease(ctx context.Context, c client.Reader, namespace string, now time.Time) (LeaseInfo, error) {
	lease := &coordinationv1.Lease{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: LeaseName}, lease); err != nil {
		if apierrors.IsNotFound(err) {
			return LeaseInfo{}, nil
		}
		return LeaseInfo{}, fmt.Errorf("read the Lease %s/%s: %w", namespace, LeaseName, err)
	}
	info := LeaseInfo{Holder: ptr.Deref(lease.Spec.HolderIdentity, "")}
	if info.Holder == "" {
		return LeaseInfo{}, nil
	}
	if lease.Spec.AcquireTime != nil {
		info.Since = lease.Spec.AcquireTime.Time.UTC()
	}
	if lease.Spec.RenewTime != nil {
		info.Renewed = lease.Spec.RenewTime.Time.UTC()
	}
	info.Live = live(lease, now)
	return info, nil
}
