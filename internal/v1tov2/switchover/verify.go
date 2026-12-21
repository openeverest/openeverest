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
	"maps"
	"slices"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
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

// verify checks what switch promises: the API is whole, admission accepts
// changes to every database, every database is ready under the v2
// operators, and none of their pods was replaced or restarted.
func (s *switcher) verify(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	if ok, status, err := discoveryWhole(sc); err != nil || !ok {
		return errors.Join(err, fmt.Errorf("the API discovery isn't whole: %s", status))
	}
	if err := apiServicesAvailable(ctx, sc.Client); err != nil {
		return err
	}
	if err := webhooksServed(ctx, sc.Client); err != nil {
		return err
	}
	for _, cr := range l.PerconaCRs {
		if err := dryRunUpdate(ctx, sc.Client, cr.ObjRef); err != nil {
			return err
		}
	}
	if err := noControllers(ctx, sc.Client, l.PerconaCRs); err != nil {
		return err
	}
	if err := s.waitReady(ctx, sc, l); err != nil {
		return err
	}
	if err := podsKept(ctx, sc.Client, l.SwitchSnapshot); err != nil {
		return err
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

// waitReady waits for every Percona cluster to be ready.
func (s *switcher) waitReady(ctx context.Context, sc *steps.Context, l *state.Ledger) error {
	return s.wait(ctx, sc, "the databases to be ready", s.o.readyTimeout(), func(ctx context.Context) (bool, string, error) {
		var pending []string
		for _, cr := range l.PerconaCRs {
			u, err := getRecorded(ctx, sc.Client, cr.ObjRef)
			if err != nil {
				return false, "", err
			}
			if u == nil {
				return false, "", steps.StopWaiting(fmt.Errorf("%w: %s is gone", report.ErrVerification, cr.ObjRef))
			}
			if st, _, _ := unstructured.NestedString(u.Object, "status", "state"); st != readyState {
				pending = append(pending, fmt.Sprintf("%s (%s)", cr.Key(), st))
			}
		}
		return len(pending) == 0, "not ready: " + strings.Join(pending, ", "), nil
	})
}

// podsKept checks the pods of snap are still there, with the same UIDs,
// and none of their containers restarted since.
func podsKept(ctx context.Context, c client.Reader, snap *state.PodSnapshot) error {
	if snap == nil {
		return nil
	}
	var problems []string
	for _, rec := range snap.Pods {
		pod := &corev1.Pod{}
		if err := c.Get(ctx, client.ObjectKey{Namespace: rec.Namespace, Name: rec.Name}, pod); err != nil {
			if apierrors.IsNotFound(err) {
				problems = append(problems, fmt.Sprintf("%s/%s is gone", rec.Namespace, rec.Name))
				continue
			}
			return err
		}
		if pod.UID != rec.UID {
			problems = append(problems, fmt.Sprintf("%s/%s was replaced", rec.Namespace, rec.Name))
			continue
		}
		now := podRecord(pod)
		for _, name := range slices.Sorted(maps.Keys(now.Restarts)) {
			if now.Restarts[name] > rec.Restarts[name] {
				problems = append(problems, fmt.Sprintf("%s/%s: the container %s restarted (%d, was %d)",
					rec.Namespace, rec.Name, name, now.Restarts[name], rec.Restarts[name],
				))
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: switch disturbed database pods: %s", report.ErrVerification, strings.Join(problems, "; "))
	}
	return nil
}

// apiServicesAvailable checks that every APIService is available: one
// that isn't breaks the API discovery of every client.
func apiServicesAvailable(ctx context.Context, c client.Reader) error {
	items, err := kube.List(ctx, c, apiServiceGVK(), "")
	if err != nil {
		return err
	}
	var down []string
	for _, a := range items {
		conds, _, _ := unstructured.NestedSlice(a.Object, "status", "conditions")
		for _, cd := range conds {
			m, _ := cd.(map[string]any)
			if m["type"] == "Available" && m["status"] != "True" {
				down = append(down, a.GetName())
			}
		}
	}
	if len(down) > 0 {
		return fmt.Errorf("APIServices are unavailable: %s", strings.Join(down, ", "))
	}
	return nil
}

// webhooksServed checks that every admission webhook that calls a Service
// calls one that exists: one that doesn't rejects, or slows, every request
// it matches.
func webhooksServed(ctx context.Context, c client.Reader) error {
	var services []*admissionregistrationv1.ServiceReference
	var vwc admissionregistrationv1.ValidatingWebhookConfigurationList
	if err := c.List(ctx, &vwc); err != nil {
		return err
	}
	for _, cfg := range vwc.Items {
		for _, w := range cfg.Webhooks {
			services = append(services, w.ClientConfig.Service)
		}
	}
	var mwc admissionregistrationv1.MutatingWebhookConfigurationList
	if err := c.List(ctx, &mwc); err != nil {
		return err
	}
	for _, cfg := range mwc.Items {
		for _, w := range cfg.Webhooks {
			services = append(services, w.ClientConfig.Service)
		}
	}
	var missing []string
	for _, svc := range services {
		if svc == nil {
			continue
		}
		err := c.Get(ctx, client.ObjectKey{Namespace: svc.Namespace, Name: svc.Name}, &corev1.Service{})
		if apierrors.IsNotFound(err) {
			missing = append(missing, svc.Namespace+"/"+svc.Name)
		} else if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("admission webhooks call Services that don't exist: %s", strings.Join(slices.Compact(missing), ", "))
	}
	return nil
}
