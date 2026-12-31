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

// Package apihealth finds what of a cluster's API is broken already: API
// group versions whose discovery fails, APIServices that aren't Available,
// and admission webhooks whose Service is missing or has no ready
// endpoints. switch works around what is broken before it starts; assess
// tells the user about it.
package apihealth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// APIServiceGVK is the kind of the aggregated APIs' registrations.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a struct.
var APIServiceGVK = schema.GroupVersionKind{Group: "apiregistration.k8s.io", Version: "v1", Kind: "APIService"}

// Report is what of the cluster's API is broken.
type Report struct {
	// Groups are the API group versions whose discovery fails, but for
	// those of an APIService in APIServices.
	Groups []Group `json:"groups,omitempty"`
	// APIServices are the APIServices that aren't Available.
	APIServices []APIService `json:"apiServices,omitempty"`
	// Webhooks are the admission webhooks whose Service is missing or has
	// no ready endpoints.
	Webhooks []Webhook `json:"webhooks,omitempty"`
	// Error is why the check couldn't be made, e.g. a permission missing;
	// the rest is then empty.
	Error string `json:"error,omitempty"`
}

// Group is an API group version whose discovery fails.
type Group struct {
	// GroupVersion is e.g. metrics.k8s.io/v1beta1.
	GroupVersion string `json:"groupVersion"`
	Error        string `json:"error"`
}

// APIService is an APIService that isn't Available.
type APIService struct {
	// Name is e.g. v1beta1.metrics.k8s.io.
	Name string `json:"name"`
	// Service is the namespace/name of the Service that serves it.
	Service string `json:"service,omitempty"`
	// Reason and Message are those of its Available condition, if it has
	// one.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// Webhook is an admission webhook whose Service is missing or has no ready
// endpoints.
type Webhook struct {
	// Kind is ValidatingWebhookConfiguration or
	// MutatingWebhookConfiguration.
	Kind          string `json:"kind"`
	Configuration string `json:"configuration"`
	// Name is the webhook's, e.g. vdatabasecluster.everest.percona.com.
	Name string `json:"name"`
	// Service is its Service's namespace/name.
	Service string `json:"service"`
	// ServiceMissing is set when the Service doesn't exist; otherwise it
	// has no ready endpoints.
	ServiceMissing bool `json:"serviceMissing,omitempty"`
	// FailurePolicy is Fail or Ignore.
	FailurePolicy string `json:"failurePolicy"`
}

// Empty reports whether nothing is broken.
func (r *Report) Empty() bool {
	return r == nil || len(r.Groups)+len(r.APIServices)+len(r.Webhooks) == 0
}

// Check returns what of the cluster's API is broken, reading it with c.
// discover returns the error of discovering every group and version, which
// is a *discovery.ErrGroupDiscoveryFailed when only some fail. Check only
// reads.
func Check(ctx context.Context, c client.Reader, discover func() error) (*Report, error) {
	r := &Report{}
	var err error
	if r.APIServices, err = unavailableAPIServices(ctx, c); err != nil {
		return nil, err
	}
	if r.Groups, err = failedGroups(discover(), r.APIServices); err != nil {
		return nil, err
	}
	if r.Webhooks, err = brokenWebhooks(ctx, c); err != nil {
		return nil, err
	}
	return r, nil
}

// Discover returns discover for Check, of the cluster dc discovers.
func Discover(dc discovery.DiscoveryInterface) func() error {
	return func() error {
		_, _, err := dc.ServerGroupsAndResources()
		return err
	}
}

// failedGroups returns the group versions err says discovery failed for,
// sorted, but for those an unavailable APIService of apis already explains.
func failedGroups(err error, apis []APIService) ([]Group, error) {
	if err == nil {
		return nil, nil
	}
	var failed *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &failed) {
		return nil, fmt.Errorf("discover the cluster's API: %w", err)
	}
	var out []Group
	for gv, gerr := range failed.Groups {
		if slices.ContainsFunc(apis, func(a APIService) bool { return a.Name == gv.Version+"."+gv.Group }) {
			continue
		}
		out = append(out, Group{GroupVersion: gv.String(), Error: gerr.Error()})
	}
	slices.SortFunc(out, func(a, b Group) int { return strings.Compare(a.GroupVersion, b.GroupVersion) })
	return out, nil
}

// unavailableAPIServices returns the APIServices whose Available condition
// isn't True, sorted by name.
func unavailableAPIServices(ctx context.Context, c client.Reader) ([]APIService, error) {
	apis, err := kube.List(ctx, c, APIServiceGVK, "")
	if err != nil {
		if kube.IsNoKind(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list APIServices: %w", err)
	}
	var out []APIService
	for i := range apis {
		a := &apis[i]
		status, reason, message := availableCondition(a)
		if status == string(corev1.ConditionTrue) {
			continue
		}
		api := APIService{Name: a.GetName(), Reason: reason, Message: message}
		ns, _, _ := unstructured.NestedString(a.Object, "spec", "service", "namespace")
		name, _, _ := unstructured.NestedString(a.Object, "spec", "service", "name")
		if name != "" {
			api.Service = ns + "/" + name
		}
		out = append(out, api)
	}
	slices.SortFunc(out, func(a, b APIService) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// availableCondition returns the status, reason and message of the
// Available condition of APIService a, or "" when it has none.
func availableCondition(a *unstructured.Unstructured) (string, string, string) {
	conditions, _, _ := unstructured.NestedSlice(a.Object, "status", "conditions")
	for _, cd := range conditions {
		m, _ := cd.(map[string]any)
		if m["type"] != "Available" {
			continue
		}
		status, _ := m["status"].(string)
		reason, _ := m["reason"].(string)
		message, _ := m["message"].(string)
		return status, reason, message
	}
	return "", "", ""
}

// hook is an admission webhook, of either kind.
type hook struct {
	kind, configuration, name string
	service                   *admissionregistrationv1.ServiceReference
	policy                    *admissionregistrationv1.FailurePolicyType
}

// brokenWebhooks returns the admission webhooks whose Service is missing or
// has no ready endpoints, in the order of their configurations' kinds and
// names.
func brokenWebhooks(ctx context.Context, c client.Reader) ([]Webhook, error) {
	hooks, err := webhooks(ctx, c)
	if err != nil {
		return nil, err
	}
	var out []Webhook
	for _, h := range hooks {
		if h.service == nil {
			continue // a URL outside the cluster
		}
		missing, ready, err := serviceState(ctx, c, h.service.Namespace, h.service.Name)
		if err != nil {
			return nil, err
		}
		if !missing && ready {
			continue
		}
		policy := string(admissionregistrationv1.Fail)
		if h.policy != nil {
			policy = string(*h.policy)
		}
		out = append(out, Webhook{
			Kind: h.kind, Configuration: h.configuration, Name: h.name,
			Service:        h.service.Namespace + "/" + h.service.Name,
			ServiceMissing: missing, FailurePolicy: policy,
		})
	}
	return out, nil
}

// webhooks returns the validating, then the mutating, admission webhooks,
// by configuration name.
func webhooks(ctx context.Context, c client.Reader) ([]hook, error) {
	var out []hook
	var validating admissionregistrationv1.ValidatingWebhookConfigurationList
	if err := c.List(ctx, &validating); err != nil {
		return nil, fmt.Errorf("list ValidatingWebhookConfigurations: %w", err)
	}
	slices.SortFunc(validating.Items, func(a, b admissionregistrationv1.ValidatingWebhookConfiguration) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, cfg := range validating.Items {
		for _, w := range cfg.Webhooks {
			out = append(out, hook{"ValidatingWebhookConfiguration", cfg.Name, w.Name, w.ClientConfig.Service, w.FailurePolicy})
		}
	}
	var mutating admissionregistrationv1.MutatingWebhookConfigurationList
	if err := c.List(ctx, &mutating); err != nil {
		return nil, fmt.Errorf("list MutatingWebhookConfigurations: %w", err)
	}
	slices.SortFunc(mutating.Items, func(a, b admissionregistrationv1.MutatingWebhookConfiguration) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, cfg := range mutating.Items {
		for _, w := range cfg.Webhooks {
			out = append(out, hook{"MutatingWebhookConfiguration", cfg.Name, w.Name, w.ClientConfig.Service, w.FailurePolicy})
		}
	}
	return out, nil
}

// serviceState reports whether Service namespace/name is missing, and
// whether it has a ready endpoint.
func serviceState(ctx context.Context, c client.Reader, namespace, name string) (bool, bool, error) {
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &svc); err != nil {
		if apierrors.IsNotFound(err) {
			return true, false, nil
		}
		return false, false, fmt.Errorf("read Service %s/%s: %w", namespace, name, err)
	}
	if svc.Spec.Type == corev1.ServiceTypeExternalName {
		return false, true, nil
	}
	var slices discoveryv1.EndpointSliceList
	if err := c.List(ctx, &slices, client.InNamespace(namespace),
		client.MatchingLabels{discoveryv1.LabelServiceName: name},
	); err != nil {
		return false, false, fmt.Errorf("list the EndpointSlices of Service %s/%s: %w", namespace, name, err)
	}
	for _, es := range slices.Items {
		for _, e := range es.Endpoints {
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				return false, true, nil
			}
		}
	}
	return false, false, nil
}
