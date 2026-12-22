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
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrStopWaiting ends the wait of WaitFor at once when an error of its
// condition wraps it.
var ErrStopWaiting = errors.New("stop waiting")

// StopWaiting returns err marked to end the wait of WaitFor at once.
func StopWaiting(err error) error {
	return fmt.Errorf("%w: %w", ErrStopWaiting, err)
}

// WaitFor polls cond, at the interval every, until it reports done, for at most
// timeout. It prints what it waits for, with the status cond returns and
// the time left, and on timeout returns an error with the last status.
// An error from cond is shown as the status and the wait goes on, since a
// read may fail for a moment, as when the API server restarts, unless it
// wraps ErrStopWaiting (see StopWaiting): that ends the wait at once.
func WaitFor(ctx context.Context, sc *Context, what string, timeout, every time.Duration,
	cond func(context.Context) (done bool, status string, err error),
) error {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(every)
	defer t.Stop()
	first := true
	last := ""
	for {
		done, status, err := cond(ctx)
		if err != nil && errors.Is(err, ErrStopWaiting) {
			return fmt.Errorf("wait for %s: %w", what, err)
		}
		if err == nil && done {
			if !first {
				sc.Out.Printf("  %s: done after %s", what, FormatDuration(time.Since(start)))
			}
			return nil
		}
		if ctx.Err() == nil && (err == nil || last == "" || !deadlineError(err)) {
			if err != nil {
				status = "error: " + err.Error()
			}
			sc.Out.Statusf(first || status != last, "waiting for %s: %s (%s of %s)", what, status, clock(time.Since(start)), timeout)
			first, last = false, status
		}
		select {
		case <-ctx.Done():
			return waitEnded(ctx, what, timeout, last)
		case <-t.C:
		}
	}
}

// deadlineError reports whether err is a request that failed for the
// wait's deadline, rather than a status of what it waits for: client-go's
// rate limiter refuses a request it couldn't send before the deadline
// with an error that doesn't wrap context.DeadlineExceeded.
func deadlineError(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "would exceed context deadline")
}

// waitEnded returns the error of a wait whose context ended.
func waitEnded(ctx context.Context, what string, timeout time.Duration, last string) error {
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if last == "" {
			last = "unknown"
		}
		return fmt.Errorf("timed out after %s waiting for %s; last status: %s", timeout, what, last)
	}
	return fmt.Errorf("wait for %s: %w", what, context.Cause(ctx))
}
