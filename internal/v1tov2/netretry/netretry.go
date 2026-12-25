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

// Package netretry retries the tool's downloads, such as the Hub's index and
// the charts, when they fail on something that passes: a 5xx, a 429, a
// timeout or a connection the server dropped. It doesn't retry an answer
// that won't change, such as a 404 or a 401.
package netretry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"oras.land/oras-go/v2/registry/remote/errcode"
)

// Policy bounds the retries of an operation.
type Policy struct {
	// Attempts is the most times the operation runs, the first included.
	Attempts int
	// Wait is the wait before the first retry. It doubles before each
	// next one, up to MaxWait, which also caps the wait a server asks for
	// with Retry-After.
	Wait, MaxWait time.Duration
	// Retryable tells the errors worth retrying, Transient when nil.
	Retryable func(error) bool

	// sleep waits d, or until ctx ends; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error
}

// Default runs an operation up to 5 times, waiting 1s, 2s, 4s and 8s
// between them: it rides out a failure that lasts about 15 seconds.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a struct.
var Default = Policy{Attempts: 5, Wait: time.Second, MaxWait: 8 * time.Second}

// Do runs op until it succeeds, fails with an error that isn't
// p.Retryable, ctx ends, or it has run p.Attempts times. It returns op's
// last error, which says how many times op ran when it ran more than once,
// or, when ctx ends while it waits, ctx's error wrapping op's last. The
// zero Policy is Default.
func Do(ctx context.Context, p Policy, op func(context.Context) error) error {
	if p.Attempts <= 0 {
		p.Attempts, p.Wait, p.MaxWait = Default.Attempts, Default.Wait, Default.MaxWait
	}
	retryable := p.Retryable
	if retryable == nil {
		retryable = Transient
	}
	sleep := p.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	wait := p.Wait
	for attempt := 1; ; attempt++ {
		err := op(ctx)
		if err == nil {
			return nil
		}
		if attempt == p.Attempts || ctx.Err() != nil || !retryable(err) {
			if attempt > 1 {
				return fmt.Errorf("%w (tried %d times)", err, attempt)
			}
			return err
		}
		d := min(wait, p.MaxWait)
		if ra, ok := retryAfter(err); ok {
			d = min(ra, p.MaxWait)
		}
		if serr := sleep(ctx, d); serr != nil {
			return fmt.Errorf("%w while waiting to retry; try %d failed: %w", serr, attempt, err)
		}
		wait *= 2
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// StatusError is an HTTP answer other than 200 OK.
type StatusError struct {
	URL    string
	Code   int
	Status string
	// RetryAfter is the wait the server asked for with Retry-After, when it
	// sent one in seconds.
	RetryAfter *time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("GET %s: %s", e.URL, e.Status)
}

// Transient reports whether err may pass on its own: an HTTP 408, 429 or
// 5xx other than 501, a timeout, a DNS lookup that timed out, or Dropped.
// A cancelled context is not.
func Transient(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	if se, ok := errors.AsType[*StatusError](err); ok {
		return TransientStatus(se.Code)
	}
	if er, ok := errors.AsType[*errcode.ErrorResponse](err); ok {
		return TransientStatus(er.StatusCode)
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		return dns.IsTimeout || dns.IsTemporary
	}
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || Dropped(err)
}

// Dropped reports whether err is of a connection refused, reset or closed
// early, such as in the middle of a body: what retries of HTTP answers
// alone, like Helm's registry client's, leave out.
func Dropped(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	return errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE)
}

// TransientStatus reports whether an HTTP answer of code may change on its
// own: a 408, a 429, or a 5xx other than 501.
func TransientStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	case http.StatusNotImplemented:
		return false
	default:
		return code >= 500 && code <= 599
	}
}

// maxRetryAfter bounds, in seconds, the Retry-After CheckStatus records.
const maxRetryAfter = 3600

func retryAfter(err error) (time.Duration, bool) {
	se, ok := errors.AsType[*StatusError](err)
	if !ok || se.RetryAfter == nil {
		return 0, false
	}
	return *se.RetryAfter, true
}

// Get returns the body of a GET of url with header, retried with Default.
// A body larger than limit bytes is an error. c defaults to
// http.DefaultClient.
func Get(ctx context.Context, c *http.Client, url string, header http.Header, limit int64) ([]byte, error) {
	return GetWith(ctx, Default, c, url, header, limit)
}

// GetWith is Get retried with p.
func GetWith(ctx context.Context, p Policy, c *http.Client, url string, header http.Header, limit int64) ([]byte, error) {
	if c == nil {
		c = http.DefaultClient
	}
	var data []byte
	err := Do(ctx, p, func(ctx context.Context) error {
		var err error
		data, err = get(ctx, c, url, header, limit)
		return err
	})
	return data, err
}

func get(ctx context.Context, c *http.Client, url string, header http.Header, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	maps.Copy(req.Header, header)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	if err := CheckStatus(url, resp); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", url, limit)
	}
	return data, nil
}

// CheckStatus returns a StatusError for an answer to a GET of url other
// than 200 OK, for callers that read the body themselves.
func CheckStatus(url string, resp *http.Response) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	se := &StatusError{URL: url, Code: resp.StatusCode, Status: resp.Status}
	if s, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil && s >= 0 {
		// Clamped before it is converted, which would overflow; Do caps
		// the wait at MaxWait anyway.
		d := time.Duration(min(s, maxRetryAfter)) * time.Second
		se.RetryAfter = &d
	}
	return se
}
