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

// Package inflight limits how many requests each caller has in flight.
package inflight

import (
	"sync"
)

// Limiter counts the requests in flight per key and refuses one above the
// limit. Unlike a rate limiter it never refuses a caller whose earlier
// requests have finished, however fast they come, so it bounds the work a
// caller holds at once rather than how often it asks.
type Limiter struct {
	limit int

	mu sync.Mutex
	// inFlight holds only keys with requests in flight, so it never grows
	// past the callers active at once.
	inFlight map[string]int
}

// New returns a limiter allowing limit requests in flight per key. A limit
// below one is raised to one.
func New(limit int) *Limiter {
	return &Limiter{
		limit:    max(limit, 1),
		inFlight: make(map[string]int),
	}
}

// Acquire takes a slot for key. If the key is at its limit it returns false
// and a no-op release; otherwise it returns true and the release of the
// slot, which the caller must call once the request is done. Calling release
// more than once releases the slot once.
func (l *Limiter) Acquire(key string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight[key] >= l.limit {
		return func() {}, false
	}
	l.inFlight[key]++
	var once sync.Once
	return func() { once.Do(func() { l.release(key) }) }, true
}

// InFlight returns the requests key has in flight.
func (l *Limiter) InFlight(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.inFlight[key]
}

// Keys returns how many keys have requests in flight.
func (l *Limiter) Keys() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.inFlight)
}

func (l *Limiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight[key] <= 1 {
		delete(l.inFlight, key)
		return
	}
	l.inFlight[key]--
}
