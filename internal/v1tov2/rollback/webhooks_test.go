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

package rollback

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

func webhook(name string, created time.Time, owner bool, ns, svc string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	w := &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(created)},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name:         name + ".example.com",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: ns, Name: svc}},
		}},
	}
	if owner {
		w.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: svc, UID: "d-1"}}
	}
	return w
}

// TestStaleWebhooks: the webhook configuration a v2 operator created at
// run time, which calls a Service the uninstall removed, is deleted; any
// other is left alone. verify fails while one is left.
func TestStaleWebhooks(t *testing.T) {
	t.Parallel()

	switchStarted := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	after := switchStarted.Add(time.Minute)
	stale := webhook("percona-xtradbcluster-webhook", after, true, sysNS, "percona-xtradb-cluster-operator")
	served := webhook("served", after, true, "everest", "percona-xtradb-cluster-operator")
	older := webhook("older", switchStarted.Add(-time.Hour), true, sysNS, "gone")
	unowned := webhook("unowned", after, false, sysNS, "gone")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "everest", Name: "percona-xtradb-cluster-operator"}}
	f := newFixture(t, &state.Ledger{}, stale, served, older, unowned, svc)
	o := (&fakeHelm{}).options(Options{SwitchStarted: switchStarted})

	require.NoError(t, stepByID(t, o, StepUninstallProviders)(t.Context(), f))
	assert.Contains(t, f.out.String(), "delete ValidatingWebhookConfiguration percona-xtradbcluster-webhook")
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	assert.True(t, apierrors.IsNotFound(f.c.Get(t.Context(), client.ObjectKeyFromObject(stale), got)), "the stale webhook is gone")
	for _, kept := range []client.Object{served, older, unowned} {
		require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(kept), got), "%s is kept", kept.GetName())
	}

	err := stepByID(t, o, StepVerify)(t.Context(), f)
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "ValidatingWebhookConfiguration unowned calls everest-system/gone")
	assert.NotContains(t, err.Error(), "older", "it predates switch")
}
