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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Waits of remove-olm: OLM deletes the operator Deployments of the CSVs
// deleted; when it doesn't within olmGrace, switch deletes them itself.
const (
	olmGrace     = 2 * time.Minute
	operatorsGo  = 3 * time.Minute
	operatorGate = 2 * time.Minute
)

// removeOLM deletes the OLM Subscriptions, ClusterServiceVersions,
// InstallPlans and OperatorGroups v1 has in the DB namespaces, which
// removes the Percona operators; OLM never deletes CRDs, so the custom
// resources and the database pods stay. It ends once no Percona operator
// runs anywhere in the cluster: two operators must never manage one
// cluster.
func (s *switcher) removeOLM(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	var deployments []kube.ObjRef
	for _, rec := range l.OLM {
		refs := make([]kube.ObjRef, 0, len(rec.Subscriptions))
		for _, sub := range rec.Subscriptions {
			refs = append(refs, sub.ObjRef)
		}
		refs = append(refs, rec.CSVs...)
		refs = append(refs, rec.InstallPlans...)
		refs = append(refs, rec.OperatorGroups...)
		for _, r := range refs {
			if err := deleteRecorded(ctx, sc, r, ""); err != nil {
				return err
			}
		}
		deployments = append(deployments, rec.Deployments...)
	}
	left := func(ctx context.Context) (bool, string, error) {
		var names []string
		for _, d := range deployments {
			u, err := getRecorded(ctx, sc.Client, d)
			if err != nil {
				return false, "", err
			}
			if u != nil {
				names = append(names, d.Key())
			}
		}
		return len(names) == 0, fmt.Sprintf("%d left: %s", len(names), strings.Join(names, ", ")), nil
	}
	grace := olmGrace
	if s.olmGrace > 0 {
		grace = s.olmGrace
	}
	if err := s.wait(ctx, sc, "OLM to remove the operator Deployments", grace, left); err != nil {
		if ctx.Err() != nil {
			return err
		}
		sc.Out.Actionf("OLM didn't remove them: deleting them")
		for _, d := range deployments {
			if err := deleteRecorded(ctx, sc, d, "OLM didn't"); err != nil {
				return err
			}
		}
		if err := s.wait(ctx, sc, "the operator Deployments to go", operatorsGo, left); err != nil {
			return err
		}
	}
	return s.noOperators(ctx, sc, nil)
}

// noOperators waits until no Percona operator pod runs in the cluster, but
// those keep accepts.
func (s *switcher) noOperators(ctx context.Context, sc *steps.Context, keep func(*corev1.Pod) bool) error {
	gate := operatorGate
	if s.operatorGate > 0 {
		gate = s.operatorGate
	}
	return s.wait(ctx, sc, "no Percona operator to run", gate, func(ctx context.Context) (bool, string, error) {
		pods, err := listOperatorPods(ctx, sc.Client, keep)
		if err != nil {
			return false, "", err
		}
		names := make([]string, 0, len(pods))
		for _, p := range pods {
			name := podName(p)
			if stuckTerminating(p, time.Now()) && ofReplicaSet(p) {
				if err := forceDelete(ctx, sc, p); err != nil {
					return false, "", err
				}
				name += " (terminating, deleted now)"
			} else if p.DeletionTimestamp != nil {
				name += fmt.Sprintf(" (deleted at %s)", deletedAt(p).UTC().Format("15:04:05 UTC"))
			}
			names = append(names, name)
		}
		slices.Sort(names)
		return len(names) == 0, fmt.Sprintf("%d running: %s", len(names), strings.Join(names, ", ")), nil
	})
}

// errOperatorLingers is an operator pod that didn't stop once deleted,
// which switch can't make harmless.
var errOperatorLingers = errors.New("a deleted operator still runs")

// forceDelete deletes the object of the operator pod p, which didn't stop
// once deleted, at once, without waiting for the end of its grace period,
// when the kubelet would kill it.
//
// Deleting the object alone doesn't stop a container the kubelet lost
// track of: the operator's process may linger. What makes that safe is
// its credentials: a projected, bound service account token is bound to
// the pod's UID, and the API server rejects it once the pod is gone, so a
// lingering operator can't read or write anything. A legacy token, from a
// Secret of type service-account-token, isn't bound, and stays valid: the
// operator could go on reconciling the databases v2 takes over. switch
// then refuses, and tells the user when the kubelet kills the pod.
func forceDelete(ctx context.Context, sc *steps.Context, p *corev1.Pod) error {
	legacy, err := legacyToken(ctx, sc.Client, p)
	if err != nil {
		return err
	}
	grace := ptr.Deref(p.DeletionGracePeriodSeconds, 0)
	at := deletedAt(p).UTC().Format("15:04:05 UTC")
	if legacy != "" || !boundToken(p) {
		why := "it has no bound service account token"
		if legacy != "" {
			why = "it mounts the legacy service account token of Secret " + legacy
		}
		return steps.StopWaiting(fmt.Errorf("%w: pod %s, deleted at %s, still runs. Deleting the pod object wouldn't stop "+
			"its operator: %s, which stays valid. The kubelet on %s kills it at %s, when its grace period of %ds ends. "+
			"Next: run switch again after that; if the pod still runs then, restart the kubelet on %s, or drain that node",
			errOperatorLingers, podName(p), at, why, p.Spec.NodeName,
			p.DeletionTimestamp.UTC().Format("15:04:05 UTC"), grace, p.Spec.NodeName,
		))
	}
	note := fmt.Sprintf("switch deleted the object of pod %s, which still ran on %s after its deletion at %s: "+
		"its bound token is now rejected, so the operator can't act even if its process lingers",
		podName(p), p.Spec.NodeName, deletedAt(p).UTC().Format(time.RFC3339),
	)
	sc.Out.Actionf("delete the object of pod %s at once: deleted at %s, it still runs on %s, and its grace period of %ds "+
		"ends only at %s; its bound token is now rejected, so the operator can't act even if its process lingers",
		podName(p), at, p.Spec.NodeName, grace, p.DeletionTimestamp.UTC().Format("15:04:05 UTC"),
	)
	err = sc.Client.Delete(ctx, p, client.GracePeriodSeconds(0), client.Preconditions{UID: &p.UID})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return fmt.Errorf("delete pod %s/%s: %w", p.Namespace, p.Name, err)
	}
	if sc.Progress == nil {
		return nil
	}
	_, err = sc.Progress.Update(ctx, func(pr *state.Progress) error {
		pr.AddNote(note)
		return nil
	})
	return err
}

// boundToken reports whether pod p gets a projected service account
// token, which the API server binds to the pod.
func boundToken(p *corev1.Pod) bool {
	for _, v := range p.Spec.Volumes {
		if v.Projected == nil {
			continue
		}
		for _, src := range v.Projected.Sources {
			if src.ServiceAccountToken != nil {
				return true
			}
		}
	}
	return false
}

// legacyToken returns the name of a Secret of type service-account-token
// pod p mounts, "" for none.
func legacyToken(ctx context.Context, c client.Reader, p *corev1.Pod) (string, error) {
	for _, v := range p.Spec.Volumes {
		if v.Secret == nil {
			continue
		}
		secret := &corev1.Secret{}
		err := c.Get(ctx, client.ObjectKey{Namespace: p.Namespace, Name: v.Secret.SecretName}, secret)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read Secret %s/%s of pod %s: %w", p.Namespace, v.Secret.SecretName, p.Name, err)
		}
		if secret.Type == corev1.SecretTypeServiceAccountToken {
			return secret.Name, nil
		}
	}
	return "", nil
}

// isProviderOperator reports whether pod is the operator of a locked
// provider: in the providers namespace, at the version the lockfile
// records for its engine.
func isProviderOperator(lock *planfile.Lock, namespace string) func(*corev1.Pod) bool {
	return func(pod *corev1.Pod) bool {
		if pod.Namespace != namespace || lock == nil {
			return false
		}
		engine := operatorEngine(pod)
		for _, c := range lock.Extensions {
			if inventory.Engine(c.Extension) != engine || c.OperatorVersion == "" {
				continue
			}
			for _, ctr := range pod.Spec.Containers {
				if repo, tag := splitImage(ctr.Image); isRepository(repo, operatorRepositories()[engine]) &&
					strings.TrimPrefix(tag, "v") == strings.TrimPrefix(c.OperatorVersion, "v") {
					return true
				}
			}
		}
		return false
	}
}
