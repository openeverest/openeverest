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
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// staleWebhook is a webhook configuration that calls only Services that
// don't exist.
type staleWebhook struct {
	obj     client.Object
	kind    string
	targets []string
}

// staleWebhooks returns the webhook configurations created since switch
// started that call only Services that don't exist. An operator switch
// installed may create one at run time, owned by its Deployment (the PXC
// operator's percona-xtradbcluster-webhook): Helm doesn't uninstall it,
// and the garbage collector doesn't delete a cluster-scoped object owned
// by a namespaced one. Left behind, it rejects every write to the
// resources it validates. With owned set, only those owned by a
// Deployment.
func staleWebhooks(ctx context.Context, c client.Reader, since time.Time, owned bool) ([]staleWebhook, error) {
	if since.IsZero() {
		return nil, nil
	}
	f := &webhookFilter{c: c, since: since.Truncate(time.Second), owned: owned}
	validating := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
	if err := c.List(ctx, validating); err != nil {
		return nil, fmt.Errorf("list ValidatingWebhookConfigurations: %w", err)
	}
	for i := range validating.Items {
		w := &validating.Items[i]
		services := make([]*admissionregistrationv1.ServiceReference, 0, len(w.Webhooks))
		for _, h := range w.Webhooks {
			services = append(services, h.ClientConfig.Service)
		}
		if err := f.add(ctx, "ValidatingWebhookConfiguration", w, services); err != nil {
			return nil, err
		}
	}
	mutating := &admissionregistrationv1.MutatingWebhookConfigurationList{}
	if err := c.List(ctx, mutating); err != nil {
		return nil, fmt.Errorf("list MutatingWebhookConfigurations: %w", err)
	}
	for i := range mutating.Items {
		w := &mutating.Items[i]
		services := make([]*admissionregistrationv1.ServiceReference, 0, len(w.Webhooks))
		for _, h := range w.Webhooks {
			services = append(services, h.ClientConfig.Service)
		}
		if err := f.add(ctx, "MutatingWebhookConfiguration", w, services); err != nil {
			return nil, err
		}
	}
	return f.stale, nil
}

// webhookFilter collects the stale webhook configurations.
type webhookFilter struct {
	c     client.Reader
	since time.Time
	owned bool
	stale []staleWebhook
}

// add adds obj, a webhook configuration whose webhooks call services, if
// it is stale.
func (f *webhookFilter) add(ctx context.Context, kind string, obj client.Object, services []*admissionregistrationv1.ServiceReference) error {
	if obj.GetCreationTimestamp().Time.Before(f.since) || len(services) == 0 {
		return nil
	}
	if f.owned && !slices.ContainsFunc(obj.GetOwnerReferences(), func(o metav1.OwnerReference) bool { return o.Kind == "Deployment" }) {
		return nil
	}
	targets := make([]string, 0, len(services))
	for _, s := range services {
		if s == nil {
			return nil // a URL: not ours to judge.
		}
		err := f.c.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Name}, &corev1.Service{})
		if err == nil {
			return nil
		}
		if ignoreGone(err) != nil {
			return fmt.Errorf("read the Service %s/%s %s %s calls: %w", s.Namespace, s.Name, kind, obj.GetName(), err)
		}
		targets = append(targets, s.Namespace+"/"+s.Name)
	}
	f.stale = append(f.stale, staleWebhook{obj: obj, kind: kind, targets: targets})
	return nil
}

// deleteStaleWebhooks deletes the webhook configurations the operators of
// the uninstalled providers left behind, by UID.
func (r *rollback) deleteStaleWebhooks(ctx context.Context, sc *steps.Context) error {
	stale, err := staleWebhooks(ctx, sc.Client, r.o.SwitchStarted, true)
	if err != nil {
		return err
	}
	for _, w := range stale {
		uid := w.obj.GetUID()
		if err := sc.Client.Delete(ctx, w.obj, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
			return fmt.Errorf("delete %s %s: %w", w.kind, w.obj.GetName(), err)
		}
		sc.Out.Actionf("delete %s %s (uid %s): it calls %s, which a v2 operator served", w.kind, w.obj.GetName(), uid, strings.Join(w.targets, ", "))
	}
	return nil
}
