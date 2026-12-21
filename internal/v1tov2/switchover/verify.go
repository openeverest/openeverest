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

package switchover

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// readyState is the status.state of a ready Percona cluster, for each of
// the three operators.
const readyState = "ready"

func apiServiceGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "apiregistration.k8s.io", Version: "v1", Kind: "APIService"}
}

// verify checks what switch promises: nothing of the API is broken but
// what was before, admission accepts changes to every database, the v2
// operators run and watch every database, which stays ready, with the
// init image pinned and its StatefulSets as they were, for a while; and
// none of their pods was replaced or restarted.
func (s *switcher) verify(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	if ok, status, err := apiWhole(ctx, sc, l); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("the API isn't whole: %s", status)
	}
	for _, cr := range l.PerconaCRs {
		if err := dryRunUpdate(ctx, sc.Client, cr.ObjRef); err != nil {
			return err
		}
	}
	if err := noControllers(ctx, sc.Client, l.PerconaCRs); err != nil {
		return err
	}
	if err := s.waitSettled(ctx, sc, l); err != nil {
		return err
	}
	if disturbed, err := podsKept(ctx, sc.Client, l.SwitchSnapshot, s.o.AcceptedRestarts); err != nil {
		if len(disturbed) == 0 {
			return err
		}
		return &steps.Failure{Err: err, Next: fmt.Sprintf("If switch didn't cause this, as with an OOM kill or a node drain, "+
			"run switch again with --accept-restarts=%s; otherwise, run rollback.", strings.Join(disturbed, ","),
		)}
	}
	if err := s.systemNamespaceKept(ctx, sc); err != nil {
		return err
	}
	others, err := operatorPods(ctx, sc.Client, isProviderOperator(sc.Lock, s.o.providersNamespace()))
	if err != nil {
		return err
	}
	if len(others) > 0 {
		return fmt.Errorf("%w: Percona operators run besides the providers': %s", report.ErrVerification, strings.Join(others, ", "))
	}
	if l.SwitchSnapshot != nil {
		sc.Out.Actionf("%d database pods, none replaced or restarted", len(l.SwitchSnapshot.Pods))
	}
	if len(s.o.AcceptedRestarts) > 0 {
		sc.Out.Actionf("accepted, if replaced or restarted: %s", strings.Join(s.o.AcceptedRestarts, ", "))
	}
	return nil
}

// noControllers checks no Percona cluster has a controller: adopt makes
// its Instance the controller, and refuses a cluster another object
// controls.
func noControllers(ctx context.Context, c client.Reader, crs []state.PerconaCRRecord) error {
	var controlled []string
	for _, cr := range crs {
		u, err := getRecorded(ctx, c, cr.ObjRef)
		if err != nil {
			return err
		}
		if u == nil {
			continue
		}
		if o := metav1.GetControllerOf(u); o != nil {
			controlled = append(controlled, fmt.Sprintf("%s (by %s %s)", cr.Key(), o.Kind, o.Name))
		}
	}
	if len(controlled) > 0 {
		return fmt.Errorf("%w: another object controls these databases, so they can't be adopted: %s",
			report.ErrVerification, strings.Join(controlled, ", "),
		)
	}
	return nil
}

// waitSettled waits until every Percona cluster has been settled for the
// settle time: its operator ready and watching it, its state ready, and
// nothing about to roll its pods. The status was written by v1's operator,
// and an operator writes nothing when nothing changes, so readiness alone
// doesn't show v2's operator took over: the settle time gives it time to
// reconcile, which is when it would change the StatefulSets.
func (s *switcher) waitSettled(ctx context.Context, sc *steps.Context, l *state.Ledger) error {
	var since time.Time
	return s.wait(ctx, sc, "the databases to settle under the v2 operators", s.o.readyTimeout(), func(ctx context.Context) (bool, string, error) {
		pending, err := s.unsettled(ctx, sc, l)
		if err != nil {
			return false, "", err
		}
		if len(pending) > 0 {
			since = time.Time{}
			return false, strings.Join(pending, "; "), nil
		}
		if since.IsZero() {
			since = time.Now()
		}
		left := s.o.settle() - time.Since(since)
		return left <= 0, fmt.Sprintf("settled, watching for another %s", left.Round(time.Second)), nil
	})
}

// unsettled returns what keeps the Percona clusters from being settled, and
// stops the wait on what can't settle: a cluster or StatefulSet gone or
// replaced, a StatefulSet whose spec changed, a pin gone.
func (s *switcher) unsettled(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]string, error) {
	pending, err := s.checkOperators(ctx, sc, l)
	if err != nil {
		return nil, err
	}
	for _, cr := range l.PerconaCRs {
		p, err := crSettled(ctx, sc.Client, cr.ObjRef)
		if err != nil {
			return nil, err
		}
		pending = append(pending, p...)
	}
	if l.SwitchSnapshot != nil {
		for _, rec := range l.SwitchSnapshot.StatefulSets {
			p, err := statefulSetSettled(ctx, sc.Client, rec)
			if err != nil {
				return nil, err
			}
			pending = append(pending, p...)
		}
	}
	return pending, pinsSet(ctx, sc.Client, l.Pins)
}

// crSettled returns what of the Percona cluster ref isn't settled: its
// state, and the generation its operator observed, where it reports one.
func crSettled(ctx context.Context, c client.Reader, ref kube.ObjRef) ([]string, error) {
	u, err := getRecorded(ctx, c, ref)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, steps.StopWaiting(fmt.Errorf("%w: %s is gone", report.ErrVerification, ref))
	}
	var pending []string
	if st, _, _ := unstructured.NestedString(u.Object, "status", "state"); st != readyState {
		pending = append(pending, fmt.Sprintf("%s is %q", ref.Key(), st))
	}
	if observed, ok, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration"); ok && observed != u.GetGeneration() {
		pending = append(pending, fmt.Sprintf("%s: generation %d, its operator observed %d", ref.Key(), u.GetGeneration(), observed))
	}
	return pending, nil
}

// statefulSetSettled returns what of the StatefulSet rec records isn't
// settled, and fails on a change since the snapshot: the spec of a
// StatefulSet with the OnDelete strategy, which the Percona operators use,
// changes before its operator deletes the pods, later.
func statefulSetSettled(ctx context.Context, c client.Reader, rec state.StatefulSetRecord) ([]string, error) {
	sts := &appsv1.StatefulSet{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: rec.Namespace, Name: rec.Name}, sts); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, steps.StopWaiting(fmt.Errorf("%w: the StatefulSet %s is gone", report.ErrVerification, rec.Key()))
		}
		return nil, err
	}
	switch {
	case sts.UID != rec.UID:
		return nil, steps.StopWaiting(fmt.Errorf("%w: the StatefulSet %s was replaced", report.ErrVerification, rec.Key()))
	case sts.Generation != rec.Generation:
		return nil, steps.StopWaiting(fmt.Errorf("%w: the StatefulSet %s changed since switch started (generation %d, was %d): its pods roll",
			report.ErrVerification, rec.Key(), sts.Generation, rec.Generation,
		))
	case rec.UpdateRevision != "" && sts.Status.UpdateRevision != rec.UpdateRevision:
		return nil, steps.StopWaiting(fmt.Errorf("%w: the StatefulSet %s has a new revision, %s (was %s): its pods roll",
			report.ErrVerification, rec.Key(), sts.Status.UpdateRevision, rec.UpdateRevision,
		))
	case sts.Status.CurrentRevision != "" && sts.Status.CurrentRevision != sts.Status.UpdateRevision:
		return []string{fmt.Sprintf("the StatefulSet %s is rolling to %s", rec.Key(), sts.Status.UpdateRevision)}, nil
	}
	return nil, nil
}

// pinsSet checks each init-image pin is still set: the v2 operator would
// render its own image without it, and roll the pods.
func pinsSet(ctx context.Context, c client.Reader, pins []state.PinRecord) error {
	for _, p := range pins {
		u, err := getRecorded(ctx, c, p.Object)
		if err != nil {
			return err
		}
		if u == nil {
			continue // crSettled reports it
		}
		if got, _, _ := unstructured.NestedString(u.Object, pointerFields(p.Field)...); got != p.Image {
			return steps.StopWaiting(fmt.Errorf("%w: the init image of %s is %q at %s, not the pinned %s",
				report.ErrVerification, p.Object.Key(), got, p.Field, p.Image,
			))
		}
	}
	return nil
}

// podsKept checks the pods of snap are still there, with the same UIDs,
// and none of their containers restarted since, but the pods accepted,
// namespace/name. It returns the pods disturbed.
func podsKept(ctx context.Context, c client.Reader, snap *state.PodSnapshot, accepted []string) ([]string, error) {
	if snap == nil {
		return nil, nil
	}
	var problems, disturbed []string
	for _, rec := range snap.Pods {
		key := rec.Namespace + "/" + rec.Name
		if slices.Contains(accepted, key) {
			continue
		}
		n := len(problems)
		var err error
		if problems, err = podProblems(ctx, c, rec, problems); err != nil {
			return nil, err
		}
		if len(problems) > n {
			disturbed = append(disturbed, key)
		}
	}
	if len(problems) > 0 {
		return disturbed, fmt.Errorf("%w: switch disturbed database pods: %s", report.ErrVerification, strings.Join(problems, "; "))
	}
	return nil, nil
}

// podProblems appends to problems how the pod rec records was replaced or
// restarted, if it was.
func podProblems(ctx context.Context, c client.Reader, rec state.PodRecord, problems []string) ([]string, error) {
	pod := &corev1.Pod{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: rec.Namespace, Name: rec.Name}, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return append(problems, fmt.Sprintf("%s/%s is gone", rec.Namespace, rec.Name)), nil
		}
		return nil, err
	}
	if pod.UID != rec.UID {
		return append(problems, fmt.Sprintf("%s/%s was replaced", rec.Namespace, rec.Name)), nil
	}
	live := make(map[string]corev1.ContainerStatus)
	for _, cs := range pod.Status.InitContainerStatuses {
		live[cs.Name] = cs
	}
	for _, cs := range pod.Status.ContainerStatuses {
		live[cs.Name] = cs
	}
	for _, name := range slices.Sorted(maps.Keys(rec.Restarts)) {
		cs := live[name]
		switch {
		case cs.RestartCount > rec.Restarts[name]:
			problems = append(problems, fmt.Sprintf("%s/%s: the container %s restarted (%d, was %d)",
				rec.Namespace, rec.Name, name, cs.RestartCount, rec.Restarts[name],
			))
		case cs.State.Waiting != nil:
			// Running, or done for an init container, at the snapshot: a
			// container waiting since, in CrashLoopBackOff say, isn't
			// running the database.
			problems = append(problems, fmt.Sprintf("%s/%s: the container %s is waiting: %s",
				rec.Namespace, rec.Name, name, cs.State.Waiting.Reason,
			))
		}
	}
	return problems, nil
}
