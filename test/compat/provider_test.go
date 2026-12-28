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

//go:build e2e

package compat_test

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// providerNamespace is where the test providers run.
const providerNamespace = "compat-e2e"

// providerAppLabel selects the pods of every test provider.
const providerAppLabel = "compat-e2e-provider"

// testProvider is one deployment of the test provider, running as the
// Provider it is named after.
type testProvider struct {
	name string
	// acknowledged is the core release the chart value
	// compatibility.acknowledge.coreVersion names, written on the Provider
	// as contract.AcknowledgedAnnotation; empty, none.
	acknowledged string
}

// providerObjects returns what a provider chart applies, rendered: its
// Provider, stamped with the contract version the build links as the SDK
// stamps it, its Deployment, and the RBAC every provider-sdk provider has,
// startup gate rules included. The suite applies them without Helm, as
// Argo CD or kubectl apply of rendered manifests do, a path no install-time
// check sees: only the startup gate decides.
func providerObjects(providers []testProvider) []client.Object {
	names := make([]string, 0, len(providers))
	for _, p := range providers {
		names = append(names, p.name)
	}
	const sa = "compat-e2e-provider"
	objs := make([]client.Object, 0, 4+2*len(providers))
	objs = append(objs,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: providerNamespace}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: sa, Namespace: providerNamespace}},
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: sa},
			// The base rules of provider-sdk's scaffold, with pods, which the
			// runtime watches when it may.
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{"core.openeverest.io"}, Resources: []string{"instances"}, Verbs: []string{"get", "list", "watch", "update", "patch"}},
				{APIGroups: []string{"core.openeverest.io"}, Resources: []string{"instances/status"}, Verbs: []string{"get", "update", "patch"}},
				{APIGroups: []string{"core.openeverest.io"}, Resources: []string{"instances/finalizers"}, Verbs: []string{"update"}},
				{APIGroups: []string{"core.openeverest.io"}, Resources: []string{"providers"}, Verbs: []string{"get", "list", "watch"}},
				{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
				{APIGroups: []string{"events.k8s.io"}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
				{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get", "list", "watch"}},
				{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}},
				// The startup gate's rules, which provider-runtime documents
				// in reconciler/startup_gate.go.
				{APIGroups: []string{"apiextensions.k8s.io"}, Resources: []string{"customresourcedefinitions"}, ResourceNames: []string{providersCRD}, Verbs: []string{"get"}},
				{APIGroups: []string{"core.openeverest.io"}, Resources: []string{"providers/status"}, ResourceNames: names, Verbs: []string{"patch"}},
			},
		},
		&rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: sa},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: sa},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: sa, Namespace: providerNamespace}},
		},
	)
	for _, p := range providers {
		annotations := map[string]string{contract.VersionAnnotation: contract.Version}
		if p.acknowledged != "" {
			annotations[contract.AcknowledgedAnnotation] = p.acknowledged
		}
		labels := map[string]string{"app.kubernetes.io/name": providerAppLabel, "app.kubernetes.io/instance": p.name}
		objs = append(objs,
			&corev1alpha1.Provider{ObjectMeta: metav1.ObjectMeta{Name: p.name, Annotations: annotations}},
			&appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: p.name, Namespace: providerNamespace, Labels: labels},
				Spec: appsv1.DeploymentSpec{
					Replicas: new(int32(1)),
					Selector: &metav1.LabelSelector{MatchLabels: labels},
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: labels},
						Spec:       providerPodSpec(p.name, sa),
					},
				},
			},
		)
	}
	return objs
}

func providerPodSpec(name, serviceAccount string) corev1.PodSpec {
	probe := func(path string) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(8082)}},
			PeriodSeconds: 2,
		}
	}
	return corev1.PodSpec{
		ServiceAccountName: serviceAccount,
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   new(true),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		Containers: []corev1.Container{{
			Name:            "provider",
			Image:           cfg.providerImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Args:            []string{"--name=" + name},
			ReadinessProbe:  probe("/readyz"),
			LivenessProbe:   probe("/healthz"),
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: new(false),
				ReadOnlyRootFilesystem:   new(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
		}},
	}
}

// providerPod returns the provider's only pod, or errNotYet while it has
// none or more than one, as during a rollout.
func providerPod(ctx context.Context, name string) (*corev1.Pod, error) {
	pods := &corev1.PodList{}
	if err := k8s.List(ctx, pods, client.InNamespace(providerNamespace),
		client.MatchingLabels{"app.kubernetes.io/instance": name},
	); err != nil {
		return nil, err
	}
	live := slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool { return p.DeletionTimestamp != nil })
	if len(live) != 1 {
		return nil, fmt.Errorf("%w: provider %s has %d pods", errNotYet, name, len(live))
	}
	return &live[0], nil
}

// podReady reports whether pod is running and ready, and why not.
func podReady(pod *corev1.Pod) (bool, string) {
	if pod.Status.Phase != corev1.PodRunning {
		return false, "phase " + string(pod.Status.Phase)
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue, "Ready " + string(c.Status) + ": " + c.Message
		}
	}
	return false, "no Ready condition"
}

// runningContractVersion returns the contract version the provider's last
// started build recorded on its Provider, the RUNNING column of the
// documented kubectl get providers.
func runningContractVersion(ctx context.Context, name string) (string, error) {
	p := &corev1alpha1.Provider{}
	if err := k8s.Get(ctx, client.ObjectKey{Name: name}, p); err != nil {
		return "", err
	}
	return p.Status.ContractVersion, nil
}

// gateEventRecorded returns nil once the startup gate recorded an Event
// with reason on the Provider name, the Event kubectl describe provider
// shows, and errNotYet before.
func gateEventRecorded(ctx context.Context, name, reason string) error {
	events := &eventsv1.EventList{}
	if err := k8s.List(ctx, events); err != nil {
		return err
	}
	var seen []string
	for _, e := range events.Items {
		if e.Regarding.Kind != "Provider" || e.Regarding.Name != name {
			continue
		}
		if e.Reason == reason {
			return nil
		}
		seen = append(seen, e.Reason)
	}
	return fmt.Errorf("%w: no %s Event on Provider %s; its Events: [%s]", errNotYet, reason, name, strings.Join(seen, ", "))
}
