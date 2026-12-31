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

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// freeze deletes the v1 admission webhooks, then scales the v1 operator and
// server to zero and waits for their pods to go. The webhooks go first:
// they fail closed, so with the operator gone they would reject every later
// change to a v1 object.
func (s *switcher) freeze(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	for _, w := range l.Webhooks {
		if err := deleteRecorded(ctx, sc, w, "it calls the v1 operator"); err != nil {
			return err
		}
	}
	var selectors []podSelector
	for _, w := range l.Workloads {
		d := &appsv1.Deployment{}
		if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: w.Name}, d); err != nil {
			if client.IgnoreNotFound(err) == nil {
				continue
			}
			return fmt.Errorf("read %s: %w", w.ObjRef, err)
		}
		if d.UID != w.UID {
			sc.Out.Actionf("skip %s: another Deployment has its name now", w.ObjRef)
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
		if err != nil {
			return fmt.Errorf("the selector of %s: %w", w.ObjRef, err)
		}
		selectors = append(selectors, podSelector{namespace: d.Namespace, name: d.Name, selector: sel})
		if d.Spec.Replicas != nil && *d.Spec.Replicas == 0 {
			continue
		}
		if _, err := patchRecorded(ctx, sc.Client, w.ObjRef, nil, []op{{Op: opReplace, Path: "/spec/replicas", Value: 0}}); err != nil {
			return err
		}
		sc.Out.Actionf("scale %s to 0 (was %d)", w.ObjRef, w.Replicas)
	}
	return s.wait(ctx, sc, "the v1 operator and server pods to go", 3*time.Minute, func(ctx context.Context) (bool, string, error) {
		var left []string
		for _, ps := range selectors {
			var pods corev1.PodList
			if err := sc.Client.List(ctx, &pods, client.InNamespace(ps.namespace), client.MatchingLabelsSelector{Selector: ps.selector}); err != nil {
				return false, "", err
			}
			for _, p := range pods.Items {
				left = append(left, p.Namespace+"/"+p.Name)
			}
		}
		return len(left) == 0, fmt.Sprintf("%d left: %s", len(left), strings.Join(left, ", ")), nil
	})
}

// verifyFreeze checks that no v1 webhook remains: a server-side dry run
// of an update of a DatabaseCluster is admitted.
func (s *switcher) verifyFreeze(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	return dryRunUpdate(ctx, sc.Client, firstOfKind(l.V1Objects, inventory.DatabaseClusterGVK().Kind))
}

// firstOfKind returns the first of refs of kind, a zero ObjRef if none.
func firstOfKind(refs []kube.ObjRef, kind string) kube.ObjRef {
	for _, r := range refs {
		if r.Kind == kind {
			return r
		}
	}
	return kube.ObjRef{}
}

// dryRunUpdate updates ref's object as it is, as a server-side dry run, to
// check that admission accepts changes to it. A zero ref, or an object
// gone, passes.
func dryRunUpdate(ctx context.Context, c client.Client, ref kube.ObjRef) error {
	if ref.Name == "" {
		return nil
	}
	u, err := getRecorded(ctx, c, ref)
	if err != nil || u == nil {
		return err
	}
	if err := c.Update(ctx, u, client.DryRunAll); err != nil {
		return fmt.Errorf("admission rejects a change to %s: %w", ref, err)
	}
	return nil
}

// podSelector selects the pods of a Deployment.
type podSelector struct {
	namespace, name string
	selector        labels.Selector
}
