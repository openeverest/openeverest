// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package switchover

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// BrokenAPI returns what of the cluster's API is broken: the API groups
// discovery fails for, the unavailable APIServices, and the Services that
// admission webhooks call and that don't exist. Switch records it before it
// changes anything, leaves it as it is, and fails only on what breaks
// later: a metrics-server that was down before switch is the cluster's
// business, an APIService of v1's left behind is switch's.
func BrokenAPI(ctx context.Context, c client.Reader, cfg *rest.Config) (*state.BrokenAPI, error) {
	groups, err := failedGroups(cfg)
	if err != nil {
		return nil, err
	}
	apiServices, err := unavailableAPIServices(ctx, c)
	if err != nil {
		return nil, err
	}
	webhooks, err := missingWebhookServices(ctx, c)
	if err != nil {
		return nil, err
	}
	return &state.BrokenAPI{Groups: groups, APIServices: apiServices, WebhookServices: webhooks}, nil
}

// failedGroups returns the group/versions discovery fails for.
func failedGroups(cfg *rest.Config) ([]string, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	_, _, err = dc.ServerGroupsAndResources()
	if err == nil {
		return nil, nil
	}
	var failed *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &failed) {
		return nil, fmt.Errorf("discover the API: %w", err)
	}
	out := make([]string, 0, len(failed.Groups))
	for gv := range failed.Groups {
		out = append(out, gv.String())
	}
	slices.Sort(out)
	return out, nil
}

// unavailableAPIServices returns the names of the APIServices that aren't
// available: each breaks the discovery of its group.
func unavailableAPIServices(ctx context.Context, c client.Reader) ([]string, error) {
	items, err := kube.List(ctx, c, apiServiceGVK(), "")
	if err != nil {
		return nil, err
	}
	var down []string
	for _, a := range items {
		if !apiServiceAvailable(&a) {
			down = append(down, a.GetName())
		}
	}
	slices.Sort(down)
	return down, nil
}

// apiServiceAvailable reports whether the APIService a reports itself
// available.
func apiServiceAvailable(a *unstructured.Unstructured) bool {
	conds, _, _ := unstructured.NestedSlice(a.Object, "status", "conditions")
	for _, cd := range conds {
		if m, _ := cd.(map[string]any); m["type"] == "Available" {
			return m["status"] == "True"
		}
	}
	return false
}

// missingWebhookServices returns the Services, namespace/name, that
// admission webhooks call and that don't exist: such a webhook rejects, or
// slows, every request it matches.
func missingWebhookServices(ctx context.Context, c client.Reader) ([]string, error) {
	var services []*admissionregistrationv1.ServiceReference
	var vwc admissionregistrationv1.ValidatingWebhookConfigurationList
	if err := c.List(ctx, &vwc); err != nil {
		return nil, err
	}
	for _, cfg := range vwc.Items {
		for _, w := range cfg.Webhooks {
			services = append(services, w.ClientConfig.Service)
		}
	}
	var mwc admissionregistrationv1.MutatingWebhookConfigurationList
	if err := c.List(ctx, &mwc); err != nil {
		return nil, err
	}
	for _, cfg := range mwc.Items {
		for _, w := range cfg.Webhooks {
			services = append(services, w.ClientConfig.Service)
		}
	}
	var missing []string
	for _, svc := range services {
		if svc == nil {
			continue
		}
		err := c.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: svc.Name}, &corev1.Service{})
		if apierrors.IsNotFound(err) {
			missing = append(missing, svc.Namespace+"/"+svc.Name)
		} else if err != nil {
			return nil, err
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing), nil
}

// newlyBroken returns what of now isn't in base, what switch found broken
// before it started. What v1's own APIServices break never counts as found
// before: switch deletes them, so it must not leave their groups broken.
func newlyBroken(base, now *state.BrokenAPI, v1APIServices []kube.ObjRef) *state.BrokenAPI {
	if now == nil {
		return &state.BrokenAPI{}
	}
	if base == nil {
		base = &state.BrokenAPI{}
	}
	v1Names := make([]string, 0, len(v1APIServices))
	v1Groups := make([]string, 0, len(v1APIServices))
	for _, a := range v1APIServices {
		v1Names = append(v1Names, a.Name)
		v1Groups = append(v1Groups, apiServiceGroupVersion(a.Name))
	}
	return &state.BrokenAPI{
		Groups:          notIn(now.Groups, notIn(base.Groups, v1Groups)),
		APIServices:     notIn(now.APIServices, notIn(base.APIServices, v1Names)),
		WebhookServices: notIn(now.WebhookServices, base.WebhookServices),
	}
}

// apiServiceGroupVersion returns the group/version an APIService named
// <version>.<group> serves.
func apiServiceGroupVersion(name string) string {
	version, group, _ := strings.Cut(name, ".")
	return group + "/" + version
}

// notIn returns the items of items that aren't in known.
func notIn(items, known []string) []string {
	var out []string
	for _, i := range items {
		if !slices.Contains(known, i) {
			out = append(out, i)
		}
	}
	return out
}

// baseline returns what of the API was broken when switch took its
// snapshot, nil when nothing was, or no snapshot was taken.
func baseline(l *state.Ledger) *state.BrokenAPI {
	if l.SwitchSnapshot == nil {
		return nil
	}
	return l.SwitchSnapshot.Broken
}

// apiWhole reports whether nothing of the API is broken but what was
// before switch, and what is broken anew.
func apiWhole(ctx context.Context, sc *steps.Context, l *state.Ledger) (bool, string, error) {
	now, err := BrokenAPI(ctx, sc.Client, sc.REST)
	if err != nil {
		return false, "", err
	}
	fresh := newlyBroken(baseline(l), now, l.APIServices)
	if fresh.Empty() {
		return true, "", nil
	}
	return false, "broken since switch started: " + fresh.String(), nil
}
