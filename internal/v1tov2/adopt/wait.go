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
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// crReady is the state of a ready Percona cluster, in every engine.
const crReady = "ready"

// waitReady waits until the Instance is Ready, the operator reports the
// cluster ready and the cluster's workloads run their latest revision, for
// several polls in a row, so that the roll the adoption started has
// finished. An Instance that reports, for longer than the grace period,
// that it doesn't control an object it applies fails the wait: the tool
// never hands an object over by itself.
func (a *adoption) waitReady(ctx context.Context, sc *steps.Context) error {
	var notControlledSince time.Time
	stable := 0
	what := fmt.Sprintf("the provider to take %s over", a.db.Key())
	return steps.WaitFor(ctx, sc, what, a.opts.Timeout, a.opts.Poll, func(ctx context.Context) (bool, string, error) {
		in, err := kube.Get(ctx, sc.Client, InstanceGVK(), a.db.Plan.Namespace, a.db.Plan.Name)
		if apierrors.IsNotFound(err) {
			return false, "", steps.StopWaiting(fmt.Errorf("the Instance %s is gone", a.db.Key()))
		}
		if err != nil {
			stable = 0
			return false, "read the Instance: " + err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		conds := instanceConditions(in)
		if c := meta.FindStatusCondition(conds, corev1alpha1.ConditionSynced); c != nil &&
			c.Status == metav1.ConditionFalse && c.Reason == corev1alpha1.ReasonResourceNotControlled {
			if notControlledSince.IsZero() {
				notControlledSince = time.Now()
			}
			if time.Since(notControlledSince) > a.opts.NotControlledGrace {
				return false, "", steps.StopWaiting(fmt.Errorf("%w: %s. The tool hands over only the objects the plan lists; "+
					"make the Instance the controller of that object only if it is the database's, then run adopt again",
					errNotControlled, c.Message,
				))
			}
		} else {
			notControlledSince = time.Time{}
		}
		ready, readyWord := instanceReady(in, conds)
		cr, err := a.db.cr(ctx, sc.Client)
		if err != nil {
			stable = 0
			return false, readyWord + ", " + err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		crState, crDone := clusterState(cr)
		settled, workloads, err := workloadsSettled(ctx, sc.Client, a.db)
		if err != nil {
			stable = 0
			return false, readyWord + ", " + err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		status := fmt.Sprintf("Instance %s, %s %s, %s", readyWord, cr.GetKind(), crState, workloads)
		if ready && crDone && settled {
			stable++
		} else {
			stable = 0
		}
		return stable >= a.opts.StablePolls, status, nil
	})
}

func instanceConditions(in *unstructured.Unstructured) []metav1.Condition {
	raw, _, _ := unstructured.NestedSlice(in.Object, "status", "conditions")
	conds := make([]metav1.Condition, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		var c metav1.Condition
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &c); err == nil {
			conds = append(conds, c)
		}
	}
	return conds
}

// instanceReady reports whether the Instance is Ready for its current
// generation, and says how it is.
func instanceReady(in *unstructured.Unstructured, conds []metav1.Condition) (bool, string) {
	c := meta.FindStatusCondition(conds, corev1alpha1.ConditionReady)
	switch {
	case c == nil:
		return false, "not ready yet"
	case c.Status != metav1.ConditionTrue:
		return false, "Ready=False (" + c.Reason + ")"
	case c.ObservedGeneration != 0 && c.ObservedGeneration < in.GetGeneration():
		return false, "Ready=True for an earlier generation"
	default:
		return true, "Ready"
	}
}

// clusterState returns the state the operator reports for the cluster,
// and whether it is ready for the cluster's current generation.
func clusterState(cr *unstructured.Unstructured) (string, bool) {
	s, _, _ := unstructured.NestedString(cr.Object, "status", "state")
	if s == "" {
		s = "without state"
	}
	if g, ok, _ := unstructured.NestedInt64(cr.Object, "status", "observedGeneration"); ok && g < cr.GetGeneration() {
		return s + " (generation not observed yet)", false
	}
	return s, s == crReady
}

// workloadsSettled reports whether every StatefulSet and Deployment of the
// database runs its latest revision on every replica, ready.
func workloadsSettled(ctx context.Context, c client.Reader, d *Database) (bool, string, error) {
	sel := selector(d.Engine(), d.Plan.Name)
	var sts appsv1.StatefulSetList
	if err := c.List(ctx, &sts, client.InNamespace(d.Plan.Namespace), sel); err != nil {
		return false, "", fmt.Errorf("list the StatefulSets: %w", err)
	}
	var deps appsv1.DeploymentList
	if err := c.List(ctx, &deps, client.InNamespace(d.Plan.Namespace), sel); err != nil {
		return false, "", fmt.Errorf("list the Deployments: %w", err)
	}
	total, settled := 0, 0
	for i := range sts.Items {
		s := &sts.Items[i]
		total++
		want := replicas(s.Spec.Replicas)
		if s.Status.ObservedGeneration >= s.Generation && s.Status.UpdatedReplicas == want && s.Status.ReadyReplicas == want {
			settled++
		}
	}
	for i := range deps.Items {
		dep := &deps.Items[i]
		total++
		want := replicas(dep.Spec.Replicas)
		if dep.Status.ObservedGeneration >= dep.Generation && dep.Status.UpdatedReplicas == want &&
			dep.Status.AvailableReplicas == want && dep.Status.Replicas == want {
			settled++
		}
	}
	return settled == total, fmt.Sprintf("%d/%d workloads rolled out", settled, total), nil
}

func replicas(r *int32) int32 {
	if r == nil {
		return 1
	}
	return *r
}
