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
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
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
	notControlled, rejected := &since{}, &since{}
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
		ready, readyWord := instanceReady(in, conds)
		cr, err := a.db.cr(ctx, sc.Client)
		if err != nil {
			stable = 0
			return false, readyWord + ", " + err.Error(), nil //nolint:nilerr // read again at the next poll.
		}
		if err := a.stuck(conds, cr, notControlled, rejected); err != nil {
			return false, "", steps.StopWaiting(err)
		}
		removed, err := a.removeLeftovers(ctx, sc, in, cr)
		if err != nil || removed {
			stable = 0
			return false, readyWord + ", removed the v1 fields the provider left", err
		}
		crState, crDone := clusterState(cr)
		settled, workloads, err := workloadsSettled(ctx, sc.Client, a.db, cr.GetUID())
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

// stuck returns why the provider can't take the cluster cr over, once
// the Instance's conditions conds have said so for longer than the grace
// period: an object it doesn't control, or the API server refusing its
// apply. notControlled and rejected track how long each has held.
func (a *adoption) stuck(conds []metav1.Condition, cr *unstructured.Unstructured, notControlled, rejected *since) error {
	var msg string
	if c := meta.FindStatusCondition(conds, corev1alpha1.ConditionSynced); c != nil &&
		c.Status == metav1.ConditionFalse && c.Reason == corev1alpha1.ReasonResourceNotControlled {
		msg = c.Message
	}
	if notControlled.check(msg) != "" && notControlled.over(a.opts.NotControlledGrace) {
		return fmt.Errorf("%w: %s. The tool hands over only the objects the plan lists; "+
			"make the Instance the controller of that object only if it is the database's, then run adopt again",
			errNotControlled, msg,
		)
	}
	if msg := rejected.check(rejectedApply(conds, cr)); msg != "" && rejected.over(a.opts.NotControlledGrace) {
		return fmt.Errorf("%w: %s. Next: the API server names the field it refuses; "+
			"correct it on the %s %s, or report it against the provider, then run adopt again",
			errApplyRejected, msg, cr.GetKind(), a.db.Key(),
		)
	}
	return nil
}

// errApplyRejected is the API server refusing the provider's apply of the
// custom resource: the provider then manages the cluster no more.
var errApplyRejected = errors.New("the API server refuses the provider's apply")

// rejectedApply returns the message of a condition of the Instance that
// says the API server refuses the provider's apply of the custom resource
// cr as invalid, "" for none.
func rejectedApply(conds []metav1.Condition, cr *unstructured.Unstructured) string {
	invalid := fmt.Sprintf("%q is invalid", cr.GetName())
	for _, c := range conds {
		if c.Status == metav1.ConditionFalse && strings.Contains(c.Message, cr.GetKind()) && strings.Contains(c.Message, invalid) {
			return c.Message
		}
	}
	return ""
}

// since tracks how long a condition has held.
type since struct {
	at time.Time
}

// check starts the clock when msg is set and stops it when it isn't, and
// returns msg.
func (s *since) check(msg string) string {
	switch {
	case msg == "":
		s.at = time.Time{}
	case s.at.IsZero():
		s.at = time.Now()
	}
	return msg
}

// over reports whether the condition has held for longer than d.
func (s *since) over(d time.Duration) bool {
	return !s.at.IsZero() && time.Since(s.at) > d
}

// synced reports whether the provider applied the current generation of
// the Instance in.
func synced(in *unstructured.Unstructured) bool {
	c := meta.FindStatusCondition(instanceConditions(in), corev1alpha1.ConditionSynced)
	return c != nil && c.Status == metav1.ConditionTrue && c.ObservedGeneration >= in.GetGeneration()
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
		if c.Message == "" {
			return false, "Ready=False (" + c.Reason + ")"
		}
		return false, "Ready=False (" + c.Reason + ": " + shorten(c.Message, maxReadyMessage) + ")"
	case c.ObservedGeneration != 0 && c.ObservedGeneration < in.GetGeneration():
		return false, "Ready=True for an earlier generation"
	default:
		return true, "Ready"
	}
}

// maxReadyMessage is the most of the Ready condition's message a wait
// shows, in bytes.
const maxReadyMessage = 200

// shorten returns s, cut to at most n bytes on a rune boundary, with an
// ellipsis when cut.
func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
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
// database runs its latest revision on every replica, ready. The database's
// workloads are those with its label, or that its cluster cr controls: the
// PXC operator doesn't label its StatefulSets, only their pods.
func workloadsSettled(ctx context.Context, c client.Reader, d *Database, cr types.UID) (bool, string, error) {
	sel := labels.SelectorFromSet(labels.Set(selector(d.Engine(), d.Plan.Name)))
	ours := func(o metav1.Object) bool {
		if sel.Matches(labels.Set(o.GetLabels())) {
			return true
		}
		ref := metav1.GetControllerOf(o)
		return ref != nil && ref.UID == cr
	}
	var sts appsv1.StatefulSetList
	if err := c.List(ctx, &sts, client.InNamespace(d.Plan.Namespace)); err != nil {
		return false, "", fmt.Errorf("list the StatefulSets: %w", err)
	}
	var deps appsv1.DeploymentList
	if err := c.List(ctx, &deps, client.InNamespace(d.Plan.Namespace)); err != nil {
		return false, "", fmt.Errorf("list the Deployments: %w", err)
	}
	total, settled := 0, 0
	for i := range sts.Items {
		s := &sts.Items[i]
		if !ours(s) {
			continue
		}
		total++
		if stsRolledOut(s) {
			settled++
		}
	}
	for i := range deps.Items {
		dep := &deps.Items[i]
		if !ours(dep) {
			continue
		}
		total++
		if deploymentRolledOut(dep) {
			settled++
		}
	}
	return settled == total, fmt.Sprintf("%d/%d workloads rolled out", settled, total), nil
}

// stsRolledOut reports whether s runs its latest revision on every
// replica, ready.
func stsRolledOut(s *appsv1.StatefulSet) bool {
	want := replicas(s.Spec.Replicas)
	return s.Status.ObservedGeneration >= s.Generation && s.Status.UpdatedReplicas == want && s.Status.ReadyReplicas == want
}

// deploymentRolledOut reports whether d runs its latest revision on every
// replica, available, and no other.
func deploymentRolledOut(d *appsv1.Deployment) bool {
	want := replicas(d.Spec.Replicas)
	return d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas == want &&
		d.Status.AvailableReplicas == want && d.Status.Replicas == want
}

func replicas(r *int32) int32 {
	if r == nil {
		return 1
	}
	return *r
}
