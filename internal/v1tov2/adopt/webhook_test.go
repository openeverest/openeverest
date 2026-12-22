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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

// webhookError is the API server's answer to a write whose admission
// webhook it couldn't reach, as seen 1s after the PXC operator took its
// leader Lease.
func webhookError(cause string) error {
	return apierrors.NewInternalError(errors.New(`failed calling webhook "validationwebhook.pxc.percona.com": failed to call webhook: ` +
		`Post "https://percona-xtradb-cluster-operator.everest-system.svc:443/validate-percona-xtradbcluster?timeout=10s": ` + cause))
}

func TestWebhookUnavailable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "connection refused", err: webhookError("dial tcp 10.96.92.46:443: connect: connection refused"), want: true},
		{name: "no endpoints", err: webhookError(`no endpoints available for service "percona-xtradb-cluster-operator"`), want: true},
		{name: "timeout", err: webhookError("context deadline exceeded"), want: true},
		{name: "untrusted certificate", err: webhookError("tls: failed to verify certificate: x509: certificate signed by unknown authority"), want: true},
		{
			name: "a refusal",
			err:  apierrors.NewForbidden(schema.GroupResource{Group: psmdbGVK.Group, Resource: "perconaservermongodbs"}, "orders", errors.New(`admission webhook "validationwebhook.pxc.percona.com" denied the request`)),
		},
		{name: "not a webhook", err: errors.New("dial tcp 127.0.0.1:6443: connect: connection refused")},
		{name: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, webhookUnavailable(tc.err))
		})
	}
}

// TestAdmissionWaitsForTheWebhook: a provider's webhook that doesn't
// answer yet, as right after switch, is waited for, and the dry run tried
// again; one that never answers fails adopt before it changes anything,
// saying the provider isn't ready. It changes webhookWait and
// webhookPoll, so it doesn't run in parallel.
//
//nolint:paralleltest // it changes package variables.
func TestAdmissionWaitsForTheWebhook(t *testing.T) {
	wait, poll := webhookWait, webhookPoll
	t.Cleanup(func() { webhookWait, webhookPoll = wait, poll })
	webhookPoll = 10 * time.Millisecond

	t.Run("it answers", func(t *testing.T) {
		webhookWait = time.Minute
		d := newDatabase("orders")
		p := patches{fail: func(n int, _ bool) error {
			if n <= 2 {
				return webhookError("dial tcp 10.96.92.46:443: connect: connection refused")
			}
			return nil
		}}
		c := p.client(t, admissionObjects()...)
		sc, out := newContext(t, c)

		require.NoError(t, AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc))
		assert.Equal(t, 3, p.dryRuns, "the dry run is tried again until the webhook answers")
		assert.Equal(t, p.all, p.dryRuns, "nothing is patched")
		assert.Contains(t, out.String(), "the admission webhook answers after")
		assert.Contains(t, out.String(), "db-a/orders: admitted")
	})
	t.Run("it never answers", func(t *testing.T) {
		webhookWait = 50 * time.Millisecond
		d := newDatabase("orders")
		p := patches{fail: func(int, bool) error {
			return webhookError("dial tcp 10.96.92.46:443: connect: connection refused")
		}}
		c := p.client(t, admissionObjects()...)
		sc, _ := newContext(t, c)

		err := AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc)
		require.ErrorIs(t, err, report.ErrPrecondition, "nothing was adopted")
		require.ErrorContains(t, err, "an admission webhook doesn't answer")
		require.ErrorContains(t, err, "so its provider isn't ready")
		assert.Equal(t, p.all, p.dryRuns, "nothing is patched")
	})
}
