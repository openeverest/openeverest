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
	"fmt"
	"maps"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// watchNamespaceEnv is the variable the Percona operators read the
// namespaces they watch from: all when empty, else a comma-separated list.
const watchNamespaceEnv = "WATCH_NAMESPACE"

// checkOperators returns what keeps the provider operators from running
// the databases of l; tests replace it, since envtest runs no pod.
func (s *switcher) checkOperators(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]string, error) {
	if s.operatorsCheck != nil {
		return s.operatorsCheck(ctx, sc, l)
	}
	return providerOperatorsReady(ctx, sc.Client, sc.Lock, s.o.providersNamespace(), engineNamespaces(l))
}

// engineNamespaces returns the namespaces of the Percona clusters of l, by
// engine.
func engineNamespaces(l *state.Ledger) map[inventory.Engine][]string {
	out := make(map[inventory.Engine][]string)
	for _, cr := range l.PerconaCRs {
		e := inventory.Engine(cr.Engine)
		if !slices.Contains(out[e], cr.Namespace) {
			out[e] = append(out[e], cr.Namespace)
		}
	}
	return out
}

// providerOperatorsReady returns what keeps the operators of the locked
// providers, in namespace, from running the databases of each engine in
// the namespaces given: an engine whose operator has no available
// Deployment, no ready pod (a pod in CrashLoopBackOff runs, but isn't
// ready), or doesn't watch one of the namespaces.
func providerOperatorsReady(ctx context.Context, c client.Reader, lock *planfile.Lock, namespace string,
	engines map[inventory.Engine][]string,
) ([]string, error) {
	var deployments appsv1.DeploymentList
	if err := c.List(ctx, &deployments, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list the Deployments of %s: %w", namespace, err)
	}
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list the pods of %s: %w", namespace, err)
	}
	ours := isProviderOperator(lock, namespace)
	var pending []string
	for _, e := range slices.Sorted(maps.Keys(engines)) {
		var deploy *appsv1.Deployment
		for i := range deployments.Items {
			d := &deployments.Items[i]
			if p := templatePod(d); ours(p) && operatorEngine(p) == e {
				deploy = d
				break
			}
		}
		if deploy == nil {
			pending = append(pending, fmt.Sprintf("no Deployment of the %s operator of the provider in %s", e, namespace))
			continue
		}
		if !deploymentAvailable(deploy) {
			pending = append(pending, fmt.Sprintf("the Deployment %s/%s isn't available", deploy.Namespace, deploy.Name))
		}
		if !slices.ContainsFunc(pods.Items, func(p corev1.Pod) bool { return ours(&p) && operatorEngine(&p) == e && podReady(&p) }) {
			pending = append(pending, fmt.Sprintf("no pod of the %s operator is ready in %s", e, namespace))
		}
		for _, ns := range engines[e] {
			if !watches(deploy, ns) {
				pending = append(pending, fmt.Sprintf("the %s operator %s/%s doesn't watch the namespace %s", e, deploy.Namespace, deploy.Name, ns))
			}
		}
	}
	return pending, nil
}

// templatePod returns a pod as d's template makes it.
func templatePod(d *appsv1.Deployment) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: *d.Spec.Template.ObjectMeta.DeepCopy(), Spec: d.Spec.Template.Spec}
	pod.Namespace = d.Namespace
	return pod
}

// deploymentAvailable reports whether d is Available.
func deploymentAvailable(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// podReady reports whether pod is Ready.
func podReady(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// watches reports whether the operator d runs watches the namespace ns: an
// operator watches what its WATCH_NAMESPACE lists, every namespace when
// it's empty or unset, or its own when it reads it from its pod's.
func watches(d *appsv1.Deployment, ns string) bool {
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, env := range c.Env {
			if env.Name != watchNamespaceEnv {
				continue
			}
			if env.ValueFrom != nil {
				return env.ValueFrom.FieldRef != nil && env.ValueFrom.FieldRef.FieldPath == "metadata.namespace" && d.Namespace == ns
			}
			if strings.TrimSpace(env.Value) == "" {
				return true
			}
			for w := range strings.SplitSeq(env.Value, ",") {
				if strings.TrimSpace(w) == ns {
					return true
				}
			}
			return false
		}
	}
	return true
}
