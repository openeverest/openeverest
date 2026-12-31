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

package adopt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Waits for an admission webhook that doesn't answer.
//
//nolint:gochecknoglobals // variables so that tests can shorten them.
var (
	// webhookWait bounds the wait for an admission webhook to answer: a
	// provider's operator serves its webhook seconds after it starts, but
	// after a switch or a rollback it may first wait for its leader Lease.
	webhookWait = 3 * time.Minute
	webhookPoll = 2 * time.Second
)

// errWebhookUnavailable is an admission webhook that didn't answer within
// webhookWait.
var errWebhookUnavailable = errors.New("an admission webhook doesn't answer")

// unreachable are the ways the API server fails to reach a webhook, as
// it words them after "failed calling webhook": its Service has no ready
// endpoint, its pod doesn't listen yet or has gone, it doesn't answer in
// time, or it serves a certificate its configuration doesn't trust yet,
// as a restarted PXC operator does until it updates the configuration.
//
//nolint:gochecknoglobals // a constant list.
var unreachable = []string{
	"connection refused",
	"no endpoints available",
	"context deadline exceeded",
	"i/o timeout",
	"Client.Timeout exceeded",
	"connection reset by peer",
	"no route to host",
	"x509: certificate signed by unknown authority",
}

// webhookUnavailable reports whether err is the API server failing to
// reach an admission webhook: the provider isn't ready yet, which isn't a
// refusal.
func webhookUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if !strings.Contains(msg, "failed calling webhook") {
		return false
	}
	for _, s := range unreachable {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// patientClient is a client whose writes wait, up to webhookWait, for an
// admission webhook that doesn't answer, and try again.
type patientClient struct {
	client.Client

	out *steps.Printer
}

func (c *patientClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return c.patiently(ctx, "create", obj, func() error { return c.Client.Create(ctx, obj, opts...) })
}

func (c *patientClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	return c.patiently(ctx, "update", obj, func() error { return c.Client.Update(ctx, obj, opts...) })
}

func (c *patientClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	return c.patiently(ctx, "patch", obj, func() error { return c.Client.Patch(ctx, obj, patch, opts...) })
}

func (c *patientClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return c.patiently(ctx, "delete", obj, func() error { return c.Client.Delete(ctx, obj, opts...) })
}

// patiently runs write, which verb names, on obj, and again every
// webhookPoll while an admission webhook doesn't answer, up to
// webhookWait.
func (c *patientClient) patiently(ctx context.Context, verb string, obj client.Object, write func() error) error {
	err := write()
	if !webhookUnavailable(err) {
		return err
	}
	what := fmt.Sprintf("%s %s %s", verb, kindOf(obj), client.ObjectKeyFromObject(obj))
	start := time.Now()
	for {
		if c.out != nil {
			c.out.Statusf(false, "waiting for the admission webhook to answer, to %s (%s of %s): %v",
				what, time.Since(start).Truncate(time.Second), webhookWait, err,
			)
		}
		if time.Since(start) >= webhookWait {
			return fmt.Errorf("%w: %s: no answer for %s, so its provider isn't ready: %w. "+
				"Next: check the provider's operator runs and its webhook Service has a ready endpoint, then run adopt again",
				errWebhookUnavailable, what, webhookWait, err,
			)
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(webhookPoll):
		}
		if err = write(); !webhookUnavailable(err) {
			if err == nil && c.out != nil {
				c.out.Actionf("the admission webhook answers after %s: %s", time.Since(start).Truncate(time.Second), what)
			}
			return err
		}
	}
}

// kindOf names the kind of obj, which a typed object may not carry.
func kindOf(obj client.Object) string {
	if k := obj.GetObjectKind().GroupVersionKind().Kind; k != "" {
		return k
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", obj), "*v1.")
}

// patient makes the writes of step s wait for admission webhooks that
// don't answer yet.
func patient(s steps.Step) steps.Step {
	wrap := func(f func(context.Context, *steps.Context) error) func(context.Context, *steps.Context) error {
		if f == nil {
			return nil
		}
		return func(ctx context.Context, sc *steps.Context) error {
			c := *sc
			c.Client = &patientClient{Client: sc.Client, out: sc.Out}
			return f(ctx, &c)
		}
	}
	s.Run, s.Verify = wrap(s.Run), wrap(s.Verify)
	return s
}
