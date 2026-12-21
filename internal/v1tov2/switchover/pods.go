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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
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
			if repo == want && isVersionTag(tag) {
				return e
			}
		}
	}
	return ""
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

// podRecord returns the record of pod: its UID and each container's
// restart count.
func podRecord(pod *corev1.Pod) state.PodRecord {
	r := state.PodRecord{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID, Restarts: make(map[string]int32)}
	for _, cs := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		r.Restarts[cs.Name] = cs.RestartCount
	}
	return r
}

// operatorPods returns the Percona operator pods of the cluster, but those
// keep accepts.
func operatorPods(ctx context.Context, c client.Reader, keep func(*corev1.Pod) bool) ([]string, error) {
	var l corev1.PodList
	if err := c.List(ctx, &l); err != nil {
		return nil, fmt.Errorf("list the pods: %w", err)
	}
	var out []string
	for i := range l.Items {
		p := &l.Items[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if e := operatorEngine(p); e != "" && (keep == nil || !keep(p)) {
			out = append(out, fmt.Sprintf("%s/%s (%s)", p.Namespace, p.Name, e))
		}
	}
	slices.Sort(out)
	return out, nil
}

// snapshot records the pods of the databases once: the baseline of the
// check that switch restarted none.
func (s *switcher) snapshot(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	if l.SwitchSnapshot != nil {
		sc.Out.Actionf("recorded earlier: %d pods at %s", len(l.SwitchSnapshot.Pods), l.SwitchSnapshot.At.UTC().Format("15:04:05 UTC"))
		return nil
	}
	pods, err := databasePods(ctx, sc.Client, dbNamespaces(sc))
	if err != nil {
		return err
	}
	snap := &state.PodSnapshot{At: metav1.Now()}
	for i := range pods {
		if ofPerconaCR(l, &pods[i]) {
			snap.Pods = append(snap.Pods, podRecord(&pods[i]))
		}
	}
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		if l.SwitchSnapshot == nil {
			l.SwitchSnapshot = snap
		}
		return nil
	}); err != nil {
		return err
	}
	sc.Out.Actionf("recorded %d pods in %s", len(snap.Pods), strings.Join(dbNamespaces(sc), ", "))
	return nil
}
