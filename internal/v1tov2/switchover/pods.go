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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// dbNamespaces returns the DB namespaces of the lockfile.
func dbNamespaces(sc *steps.Context) []string {
	if sc.Lock == nil {
		return nil
	}
	return sc.Lock.V1.DBNamespaces
}

// operatorRepositories are the image repositories of the Percona
// operators, without registry: an operator pod runs one of them, under
// whatever registry or mirror.
func operatorRepositories() map[inventory.Engine]string {
	return map[inventory.Engine]string{
		inventory.EnginePXC:        "percona/percona-xtradb-cluster-operator",
		inventory.EnginePSMDB:      "percona/percona-server-mongodb-operator",
		inventory.EnginePostgreSQL: "percona/percona-postgresql-operator",
	}
}

// splitImage returns the repository of image without its registry, and its
// tag, "" when it has none.
func splitImage(image string) (string, string) {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	tag := ""
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image, tag = image[:i], image[i+1:]
	}
	if first, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		image = rest
	}
	if rest, ok := strings.CutPrefix(image, "library/"); ok {
		image = rest
	}
	return image, tag
}

// operatorEngine returns the engine of the Percona operator pod runs, ""
// when it runs none. The operators' init containers run the operator image
// too, in the database pods, so only containers count; and the PostgreSQL
// operator's repository also held its database images, tagged after the
// operator's version (2.3.1-ppg16-postgres), so only a plain version tag
// counts.
func operatorEngine(pod *corev1.Pod) inventory.Engine {
	for _, c := range pod.Spec.Containers {
		repo, tag := splitImage(c.Image)
		for e, want := range operatorRepositories() {
			if isRepository(repo, want) && isVersionTag(tag) {
				return e
			}
		}
	}
	return ""
}

// isRepository reports whether repo, a repository without registry, is
// want, or a mirror of it under a path prefix, such as
// dockerhub-proxy/percona/percona-server-mongodb-operator: images are
// compared by repository path (D7), whatever registry or mirror serves
// them.
func isRepository(repo, want string) bool {
	return repo == want || strings.HasSuffix(repo, "/"+want)
}

// isVersionTag reports whether tag is a version, such as 1.23.1 or
// v2.8.0, or the latest tag.
func isVersionTag(tag string) bool {
	if tag == "" || tag == "latest" {
		return true
	}
	tag = strings.TrimPrefix(tag, "v")
	for part := range strings.SplitSeq(tag, ".") {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return false
		}
	}
	return true
}

// isDatabasePod reports whether pod belongs to a database: it is a
// running workload pod that isn't an operator or a Job's.
func isDatabasePod(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return false
	}
	if ctl := metav1.GetControllerOf(pod); ctl == nil || ctl.Kind == "Job" {
		return false
	}
	return operatorEngine(pod) == ""
}

// ofPerconaCR reports whether pod is one of a Percona cluster the ledger
// records, named <cluster>-*: rollback counts the same pods, and OLM's or
// anything else's in the DB namespaces stay out.
func ofPerconaCR(l *state.Ledger, pod *corev1.Pod) bool {
	return slices.ContainsFunc(l.PerconaCRs, func(cr state.PerconaCRRecord) bool {
		return cr.Namespace == pod.Namespace && strings.HasPrefix(pod.Name, cr.Name+"-")
	})
}

// databasePods returns the pods of the databases in namespaces.
func databasePods(ctx context.Context, c client.Reader, namespaces []string) ([]corev1.Pod, error) {
	var out []corev1.Pod
	for _, ns := range namespaces {
		var l corev1.PodList
		if err := c.List(ctx, &l, client.InNamespace(ns)); err != nil {
			return nil, fmt.Errorf("list the pods of %s: %w", ns, err)
		}
		for i := range l.Items {
			if isDatabasePod(&l.Items[i]) {
				out = append(out, l.Items[i])
			}
		}
	}
	return out, nil
}

// podRecord returns the record of pod: its UID and the restart count of
// each container that is ready, or each init container that completed. A
// container that wasn't, such as a sidecar crashlooping already, restarts
// for its own reasons: switch doesn't answer for it.
func podRecord(pod *corev1.Pod) state.PodRecord {
	r := state.PodRecord{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID, Restarts: make(map[string]int32)}
	for _, cs := range pod.Status.InitContainerStatuses {
		if t := cs.State.Terminated; t != nil && t.ExitCode == 0 {
			r.Restarts[cs.Name] = cs.RestartCount
		}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Ready {
			r.Restarts[cs.Name] = cs.RestartCount
		}
	}
	return r
}

// operatorPods returns the Percona operator pods of the cluster, but those
// keep accepts.
func operatorPods(ctx context.Context, c client.Reader, keep func(*corev1.Pod) bool) ([]string, error) {
	pods, err := listOperatorPods(ctx, c, keep)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(pods))
	for _, p := range pods {
		out = append(out, podName(p))
	}
	slices.Sort(out)
	return out, nil
}

// listOperatorPods returns the Percona operator pods of the cluster that
// haven't ended, but those keep accepts.
func listOperatorPods(ctx context.Context, c client.Reader, keep func(*corev1.Pod) bool) ([]*corev1.Pod, error) {
	var l corev1.PodList
	if err := c.List(ctx, &l); err != nil {
		return nil, fmt.Errorf("list the pods: %w", err)
	}
	var out []*corev1.Pod
	for i := range l.Items {
		p := &l.Items[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if operatorEngine(p) != "" && (keep == nil || !keep(p)) {
			out = append(out, p)
		}
	}
	return out, nil
}

// podName names an operator pod in a status: namespace/name (engine).
func podName(p *corev1.Pod) string {
	return fmt.Sprintf("%s/%s (%s)", p.Namespace, p.Name, operatorEngine(p))
}

// stuckAfter is how long a deleted operator pod may run on before switch
// takes it not to stop: an operator stops within seconds of its SIGTERM.
// Its grace period can be far longer, and is no bound to wait for: OLM's
// PXC operator has 600s, and a pod deleted as its container starts may
// miss its SIGTERM and run until then.
const stuckAfter = 30 * time.Second

// deletedAt returns when pod p, which has a deletionTimestamp, was
// deleted: its deletionTimestamp is when its grace period ends.
func deletedAt(p *corev1.Pod) time.Time {
	grace := time.Duration(ptr.Deref(p.DeletionGracePeriodSeconds, 0)) * time.Second
	return p.DeletionTimestamp.Add(-grace)
}

// stuckTerminating reports whether pod was deleted more than stuckAfter
// ago, and still runs.
func stuckTerminating(p *corev1.Pod, now time.Time) bool {
	return p.DeletionTimestamp != nil && now.After(deletedAt(p).Add(stuckAfter))
}

// ofReplicaSet reports whether a ReplicaSet controls pod p, as it does an
// operator's: switch never force-deletes another pod, such as a database's
// whose image an operator's repository holds.
func ofReplicaSet(p *corev1.Pod) bool {
	owner := metav1.GetControllerOf(p)
	return owner != nil && owner.Kind == "ReplicaSet"
}

// snapshot records the pods of the databases, the StatefulSets of the
// Percona clusters, and what of the API is broken already: the baseline of
// the checks that switch restarted nothing, and broke nothing. Each run of
// switch takes it again until freeze-v1 is done, since v1 runs the
// databases until then, and pods may restart for their own reasons; from
// freeze-v1 on, it is kept.
func (s *switcher) snapshot(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	if l.SwitchSnapshot != nil {
		frozen, err := stepDone(ctx, sc, ledger.StepFreezeV1)
		if err != nil {
			return err
		}
		if frozen {
			sc.Out.Actionf("recorded earlier: %d pods at %s", len(l.SwitchSnapshot.Pods), l.SwitchSnapshot.At.UTC().Format("15:04:05 UTC"))
			return nil
		}
	}
	snap, err := takeSnapshot(ctx, sc, l)
	if err != nil {
		return err
	}
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		l.SwitchSnapshot = snap
		return nil
	}); err != nil {
		return err
	}
	sc.Out.Actionf("recorded %d pods and %d StatefulSets in %s", len(snap.Pods), len(snap.StatefulSets), strings.Join(dbNamespaces(sc), ", "))
	if !snap.Broken.Empty() {
		sc.Out.Actionf("warning: part of the cluster's API is broken already, and switch leaves it so: %s", snap.Broken)
	}
	return nil
}

// takeSnapshot reads the pods and StatefulSets of the Percona clusters l
// records, and what of the API is broken.
func takeSnapshot(ctx context.Context, sc *steps.Context, l *state.Ledger) (*state.PodSnapshot, error) {
	pods, err := databasePods(ctx, sc.Client, dbNamespaces(sc))
	if err != nil {
		return nil, err
	}
	snap := &state.PodSnapshot{At: metav1.Now()}
	for i := range pods {
		if ofPerconaCR(l, &pods[i]) {
			snap.Pods = append(snap.Pods, podRecord(&pods[i]))
		}
	}
	for _, cr := range l.PerconaCRs {
		sets, err := clusterStatefulSets(ctx, sc.Client, cr.ObjRef)
		if err != nil {
			return nil, err
		}
		for i := range sets {
			snap.StatefulSets = append(snap.StatefulSets, statefulSetRecord(&sets[i]))
		}
	}
	snap.Broken, err = BrokenAPI(ctx, sc.Client, sc.REST)
	if err != nil {
		return nil, err
	}
	if snap.Broken.Empty() {
		snap.Broken = nil
	}
	return snap, nil
}

// stepDone reports whether the step id of the phase is done.
func stepDone(ctx context.Context, sc *steps.Context, id string) (bool, error) {
	p, err := sc.Progress.Load(ctx)
	if errors.Is(err, state.ErrNoProgress) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ph, ok := p.Phases[sc.Scope]
	if !ok {
		return false, nil
	}
	return slices.ContainsFunc(ph.Steps, func(st state.StepProgress) bool { return st.ID == id && st.State == state.StepDone }), nil
}

// clusterStatefulSets returns the StatefulSets of the Percona cluster cr:
// those it controls, or, for PostgreSQL, its PostgresCluster of the same
// name does.
func clusterStatefulSets(ctx context.Context, c client.Reader, cr kube.ObjRef) ([]appsv1.StatefulSet, error) {
	var list appsv1.StatefulSetList
	if err := c.List(ctx, &list, client.InNamespace(cr.Namespace)); err != nil {
		return nil, fmt.Errorf("list the StatefulSets of %s: %w", cr.Namespace, err)
	}
	var out []appsv1.StatefulSet
	for _, sts := range list.Items {
		ctl := metav1.GetControllerOf(&sts)
		if ctl != nil && (ctl.UID == cr.UID || ctl.Kind == postgresClusterKind && ctl.Name == cr.Name) {
			out = append(out, sts)
		}
	}
	slices.SortFunc(out, func(a, b appsv1.StatefulSet) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// postgresClusterKind is the kind of Crunchy's PostgresCluster, which the
// Percona PostgreSQL cluster renders, and which controls its StatefulSets.
const postgresClusterKind = "PostgresCluster"

// statefulSetRecord returns the record of sts.
func statefulSetRecord(sts *appsv1.StatefulSet) state.StatefulSetRecord {
	return state.StatefulSetRecord{
		ObjRef:         kube.ObjRef{APIVersion: "apps/v1", Kind: "StatefulSet", Namespace: sts.Namespace, Name: sts.Name, UID: sts.UID},
		Generation:     sts.Generation,
		UpdateRevision: sts.Status.UpdateRevision,
	}
}
