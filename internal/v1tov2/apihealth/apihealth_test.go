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

package apihealth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/apihealth"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func apiService(name, svcNamespace, svcName, status, reason string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(apihealth.APIServiceGVK)
	u.SetName(name)
	if svcName != "" {
		_ = unstructured.SetNestedMap(u.Object, map[string]any{"namespace": svcNamespace, "name": svcName}, "spec", "service")
	}
	if status != "" {
		_ = unstructured.SetNestedSlice(u.Object, []any{map[string]any{
			"type": "Available", "status": status, "reason": reason, "message": "it says why",
		}}, "status", "conditions",
		)
	}
	return u
}

func service(namespace, name string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func endpoints(namespace, service string, ready bool) *discoveryv1.EndpointSlice {
	return &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: service + "-abc",
			Labels: map[string]string{discoveryv1.LabelServiceName: service},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}},
	}
}

func validating(name string, hooks ...admissionregistrationv1.ValidatingWebhook) *admissionregistrationv1.ValidatingWebhookConfiguration {
	return &admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: name}, Webhooks: hooks}
}

func validatingHook(name, namespace, svc string, policy admissionregistrationv1.FailurePolicyType) admissionregistrationv1.ValidatingWebhook {
	return admissionregistrationv1.ValidatingWebhook{
		Name:          name,
		ClientConfig:  admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: namespace, Name: svc}},
		FailurePolicy: &policy,
	}
}

func noFailure() error { return nil }

func TestCheck(t *testing.T) {
	t.Parallel()

	external := "https://hooks.example.com"
	objs := []client.Object{
		apiService("v1.apps", "", "", "True", "Local"),
		apiService("v1beta1.metrics.k8s.io", "kube-system", "metrics-server", "False", "MissingEndpoints"),
		apiService("v1alpha1.custom.example.com", "custom", "custom-api", "", ""),
		service("kube-system", "metrics-server"),
		service("everest-system", "everest-webhook"), endpoints("everest-system", "everest-webhook", true),
		service("gone-soon", "draining"), endpoints("gone-soon", "draining", false),
		validating("everest", validatingHook("vdbc.everest.percona.com", "everest-system", "everest-webhook", admissionregistrationv1.Fail)),
		validating("leftover",
			validatingHook("v.leftover.example.com", "leftover", "leftover-webhook", admissionregistrationv1.Fail),
			validatingHook("w.leftover.example.com", "gone-soon", "draining", admissionregistrationv1.Ignore),
		),
		validating("outside", admissionregistrationv1.ValidatingWebhook{
			Name: "o.example.com", ClientConfig: admissionregistrationv1.WebhookClientConfig{URL: &external},
		}),
		&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "injector"},
			Webhooks: []admissionregistrationv1.MutatingWebhook{{
				Name:         "m.injector.example.com",
				ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: "injector", Name: "injector"}},
			}},
		},
	}
	discover := func() error {
		return &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
			{Group: "metrics.k8s.io", Version: "v1beta1"}:      errors.New("the server is currently unable to handle the request"),
			{Group: "custom.example.com", Version: "v1alpha1"}: errors.New("unavailable"),
			{Group: "stale.example.com", Version: "v1"}:        errors.New("stale GroupVersion discovery: stale.example.com/v1"),
		}}
	}

	r, err := apihealth.Check(t.Context(), v1test.NewClient(t, nil, objs...), discover)
	require.NoError(t, err)
	assert.Equal(t, []apihealth.Group{
		{GroupVersion: "stale.example.com/v1", Error: "stale GroupVersion discovery: stale.example.com/v1"},
	}, r.Groups, "those of an unavailable APIService are reported with it",
	)
	assert.Equal(t, []apihealth.APIService{
		{Name: "v1alpha1.custom.example.com", Service: "custom/custom-api"},
		{Name: "v1beta1.metrics.k8s.io", Service: "kube-system/metrics-server", Reason: "MissingEndpoints", Message: "it says why"},
	}, r.APIServices,
	)
	assert.Equal(t, []apihealth.Webhook{
		{
			Kind: "ValidatingWebhookConfiguration", Configuration: "leftover", Name: "v.leftover.example.com",
			Service: "leftover/leftover-webhook", ServiceMissing: true, FailurePolicy: "Fail",
		},
		{
			Kind: "ValidatingWebhookConfiguration", Configuration: "leftover", Name: "w.leftover.example.com",
			Service: "gone-soon/draining", FailurePolicy: "Ignore",
		},
		{
			Kind: "MutatingWebhookConfiguration", Configuration: "injector", Name: "m.injector.example.com",
			Service: "injector/injector", ServiceMissing: true, FailurePolicy: "Fail",
		},
	}, r.Webhooks,
	)
	assert.False(t, r.Empty())
}

func TestCheckHealthy(t *testing.T) {
	t.Parallel()

	r, err := apihealth.Check(t.Context(), v1test.NewClient(t, nil, apiService("v1.apps", "", "", "True", "Local")), noFailure)
	require.NoError(t, err)
	assert.True(t, r.Empty())
	assert.True(t, (*apihealth.Report)(nil).Empty())
}

func TestCheckFails(t *testing.T) {
	t.Parallel()

	_, err := apihealth.Check(t.Context(), v1test.NewClient(t, nil), func() error { return errors.New("connection refused") })
	require.ErrorContains(t, err, "discover the cluster's API: connection refused")

	forbidden := errors.New("forbidden")
	c := interceptor.NewClient(v1test.NewClient(t, nil), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*admissionregistrationv1.ValidatingWebhookConfigurationList); ok {
				return forbidden
			}
			return c.List(ctx, list, opts...)
		},
	})
	_, err = apihealth.Check(t.Context(), c, noFailure)
	require.ErrorIs(t, err, forbidden)
}
