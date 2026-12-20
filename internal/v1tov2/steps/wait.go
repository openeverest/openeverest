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
	"time"
)

// WaitFor polls cond, at the interval every, until it reports done, for at most
// timeout. It prints what it waits for, with the status cond returns and
// the time left, and on timeout returns an error with the last status.
// An error from cond ends the wait with that error: cond ignores the
// errors worth retrying.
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
		if err != nil && ctx.Err() == nil {
			return fmt.Errorf("wait for %s: %w", what, err)
		}
		if err == nil {
			if done {
				if !first {
					sc.Out.Printf("  %s: done after %s", what, FormatDuration(time.Since(start)))
				}
				return nil
			}
			changed := status != last
			last = status
			sc.Out.Statusf(first || changed, "waiting for %s: %s (%s of %s)", what, status, clock(time.Since(start)), timeout)
			first = false
		}
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				if last == "" {
					last = "unknown"
				}
				return fmt.Errorf("timed out after %s waiting for %s; last status: %s", timeout, what, last)
			}
			return fmt.Errorf("wait for %s: %w", what, context.Cause(ctx))
		case <-t.C:
		}
	}
}
