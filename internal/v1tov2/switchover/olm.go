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
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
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
		pods, err := operatorPods(ctx, sc.Client, keep)
		if err != nil {
			return false, "", err
		}
		return len(pods) == 0, fmt.Sprintf("%d running: %s", len(pods), strings.Join(pods, ", ")), nil
	})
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
