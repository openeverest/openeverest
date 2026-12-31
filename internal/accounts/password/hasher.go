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
	"crypto/rand"
	"errors"
	"sync"
	"time"
)

// ErrBusy is returned by a Limiter that found no free slot in time.
var ErrBusy = errors.New("too many password hashes in progress")

// Hasher hashes passwords and verifies them, as Hash and Verify do.
type Hasher interface {
	// Hash returns the PHC string of password with the current parameters.
	Hash(ctx context.Context, password string) (string, error)
	// Verify reports whether password matches encoded, and whether
	// encoded needs a rehash.
	Verify(ctx context.Context, encoded, password string) (ok, needsRehash bool, err error)
}

// Local is the Hasher that hashes in the calling goroutine without a
// bound, as the CLI does.
var Local Hasher = local{} //nolint:gochecknoglobals // a stateless value.

type local struct{}

func (local) Hash(_ context.Context, password string) (string, error) {
	return Hash(password)
}

func (local) Verify(_ context.Context, encoded, password string) (bool, bool, error) {
	return Verify(encoded, password)
}

// dummyHash is the hash of a random password with the current parameters,
// computed once. Verifying a password against it costs what verifying a
// real hash does, and never succeeds.
var dummyHash = sync.OnceValues(func() (string, error) { //nolint:gochecknoglobals // computed once per process.
	return Hash(rand.Text())
})

// DummyHash returns a hash to verify a password against when there is no
// hash to verify it against, such as for an unknown user, so that the
// attempt costs one verification all the same. It is computed at the
// first call; call it at start to keep that cost out of a login.
func DummyHash() (string, error) {
	return dummyHash()
}

// Limiter is a Hasher that runs at most a fixed number of hashes and
// verifications at once, so that a burst of logins cannot starve the
// process of CPU. A call waits for a slot for at most the Limiter's wait,
// and returns ErrBusy without hashing if none frees up.
type Limiter struct {
	next  Hasher
	slots chan struct{}
	wait  time.Duration
}

var _ Hasher = (*Limiter)(nil)

// NewLimiter returns a Limiter that runs at most slots calls of next at
// once, each waiting for a slot for at most wait.
func NewLimiter(next Hasher, slots int, wait time.Duration) *Limiter {
	return &Limiter{next: next, slots: make(chan struct{}, max(slots, 1)), wait: wait}
}

// Hash hashes password with the Limiter's next Hasher once a slot is free.
func (l *Limiter) Hash(ctx context.Context, password string) (string, error) {
	if err := l.acquire(ctx); err != nil {
		return "", err
	}
	defer l.release()
	return l.next.Hash(ctx, password)
}

// Verify verifies password with the Limiter's next Hasher once a slot is
// free.
func (l *Limiter) Verify(ctx context.Context, encoded, password string) (bool, bool, error) {
	if err := l.acquire(ctx); err != nil {
		return false, false, err
	}
	defer l.release()
	return l.next.Verify(ctx, encoded, password)
}

func (l *Limiter) acquire(ctx context.Context) error {
	select {
	case l.slots <- struct{}{}:
		return nil
	default:
	}
	timer := time.NewTimer(l.wait)
	defer timer.Stop()
	select {
	case l.slots <- struct{}{}:
		return nil
	case <-timer.C:
		return ErrBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Limiter) release() {
	<-l.slots
}
