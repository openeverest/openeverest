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

package rollback

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// v1 runs its operator and server Deployments in the system namespace,
// and its API behind the Service of its server, names.ServerService.
const (
	// v1SettingsPath is a path of v1's API that needs no login (its
	// /v1/version does).
	v1SettingsPath = "/v1/settings"
	// readyPoll is the interval of the wait for readiness.
	readyPoll = 5 * time.Second
	// statusReady is the status of a ready DatabaseCluster and the state of
	// a ready Percona custom resource.
	statusReady = "ready"
)

// verify checks that v1 is back as it was: what must not have changed
// first, then, waiting for them, v1's operator and server, OLM's operators
// at the versions v1 ran, every database ready, discovery clean and v1's
// API answering, and last that no database pod restarted since switch
// started. A change found is an error that wraps report.ErrVerification;
// what isn't ready in time is an error to run rollback again for.
func (r *rollback) verify(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	if err := r.verifyKept(ctx, sc, l); err != nil {
		return err
	}
	if err := r.notRestored(ctx, sc, l); err != nil {
		return err
	}
	orphaned, err := orphanedWebhooks(ctx, sc.Client, l)
	if err != nil {
		return err
	}
	broken, err := brokenWebhooks(ctx, sc.Client, r.o.SwitchStarted)
	if err != nil {
		return err
	}
	for _, b := range broken {
		if !slices.ContainsFunc(orphaned, func(o leftWebhook) bool { return o.obj.GetUID() == b.obj.GetUID() }) {
			orphaned = append(orphaned, b)
		}
	}
	if err := leftWebhooksError(orphaned); err != nil {
		return fmt.Errorf("%w: %w", report.ErrVerification, err)
	}
	var cs kubernetes.Interface
	var dc discovery.DiscoveryInterface
	if sc.REST != nil {
		if cs, err = kubernetes.NewForConfig(sc.REST); err != nil {
			return fmt.Errorf("create Kubernetes client: %w", err)
		}
		dc = cs.Discovery()
	}
	what := "v1, its operators and every database to be ready"
	if err := steps.WaitFor(ctx, sc, what, r.o.readyTimeout(), readyPoll, func(ctx context.Context) (bool, string, error) {
		pending, err := r.notReady(ctx, sc, l, cs, dc)
		if err != nil {
			return false, "", err
		}
		return len(pending) == 0, summarize(pending), nil
	}); err != nil {
		return err
	}
	return verifyPods(ctx, sc.Client, l)
}

// verifyKept checks what rollback must never change: the system
// namespace, the databases' custom resources, and that no release of v2
// is left.
func (r *rollback) verifyKept(ctx context.Context, sc *steps.Context, l *state.Ledger) error {
	var problems []string
	if l.SystemNamespaceUID != "" {
		ns := &corev1.Namespace{}
		if err := sc.Client.Get(ctx, types.NamespacedName{Name: r.o.SystemNamespace}, ns); err != nil {
			return fmt.Errorf("read the namespace %s: %w", r.o.SystemNamespace, err)
		}
		if ns.UID != l.SystemNamespaceUID {
			problems = append(problems, fmt.Sprintf("the namespace %s was recreated (uid %s, was %s): v1's password hashes are salted with it", r.o.SystemNamespace, ns.UID, l.SystemNamespaceUID))
		}
	}
	for _, cr := range l.PerconaCRs {
		u, err := kube.Get(ctx, sc.Client, cr.GroupVersionKind(), cr.Namespace, cr.Name)
		switch {
		case ignoreGone(err) == nil && err != nil:
			problems = append(problems, cr.String()+" is gone")
		case err != nil:
			return fmt.Errorf("read %s: %w", cr, err)
		case cr.UID != "" && u.GetUID() != cr.UID:
			problems = append(problems, fmt.Sprintf("%s was recreated (uid %s)", cr, u.GetUID()))
		}
	}
	for _, rr := range l.V2Releases {
		records, err := helmx.Records(ctx, sc.Client, rr.Namespace, rr.Name)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(records, func(rec helmx.Record) bool { return !rec.IsV1() }) {
			problems = append(problems, fmt.Sprintf("the v2 release %s/%s is still installed", rr.Namespace, rr.Name))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", report.ErrVerification, strings.Join(problems, "; "))
	}
	return nil
}

// notReady returns what isn't ready yet.
func (r *rollback) notReady(ctx context.Context, sc *steps.Context, l *state.Ledger, cs kubernetes.Interface, dc discovery.DiscoveryInterface) ([]string, error) {
	var pending []string
	for _, check := range []func(context.Context, *steps.Context, *state.Ledger) ([]string, error){
		r.deploymentsNotReady, subscriptionsNotReady, databasesNotReady,
	} {
		p, err := check(ctx, sc, l)
		if err != nil {
			return nil, err
		}
		pending = append(pending, p...)
	}
	if dc != nil {
		if _, _, err := dc.ServerGroupsAndResources(); err != nil {
			pending = append(pending, "discovery: "+err.Error())
		}
	}
	if cs != nil {
		if err := r.v1APIAnswers(ctx, sc.Client, cs); err != nil {
			pending = append(pending, "v1 API: "+err.Error())
		}
	}
	return pending, nil
}

// deploymentsNotReady returns v1's operator and server unless available.
func (r *rollback) deploymentsNotReady(ctx context.Context, sc *steps.Context, _ *state.Ledger) ([]string, error) {
	var pending []string
	for _, name := range []string{names.V1(names.OperatorDeployment), names.V1(names.ServerDeployment)} {
		d := &appsv1.Deployment{}
		if err := sc.Client.Get(ctx, types.NamespacedName{Namespace: r.o.SystemNamespace, Name: name}, d); err != nil {
			if ignoreGone(err) != nil {
				return nil, fmt.Errorf("read Deployment %s/%s: %w", r.o.SystemNamespace, name, err)
			}
			pending = append(pending, "Deployment "+name+": not found")
			continue
		}
		if !available(d) {
			pending = append(pending, "Deployment "+name+": not available")
		}
	}
	return pending, nil
}

// subscriptionsNotReady returns the recorded Subscriptions that don't run
// the CSV v1 ran.
func subscriptionsNotReady(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]string, error) {
	var pending []string
	for _, o := range l.OLM {
		for _, s := range o.Subscriptions {
			ran := ranCSV(o, s)
			if ran == "" {
				continue
			}
			sub, err := kube.Get(ctx, sc.Client, olmGVK("Subscription"), s.Namespace, s.Name)
			if err != nil {
				if ignoreGone(err) != nil {
					return nil, fmt.Errorf("read %s: %w", s.ObjRef, err)
				}
				pending = append(pending, fmt.Sprintf("Subscription %s/%s: not found", s.Namespace, s.Name))
				continue
			}
			if got, _, _ := unstructured.NestedString(sub.Object, "status", "installedCSV"); got != ran {
				pending = append(pending, fmt.Sprintf("Subscription %s/%s: installed %q, v1 ran %s", s.Namespace, s.Name, got, ran))
			}
		}
	}
	return pending, nil
}

// databasesNotReady returns the DatabaseClusters and recorded Percona
// custom resources that aren't ready.
func databasesNotReady(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]string, error) {
	var pending []string
	dcs, err := kube.List(ctx, sc.Client, inventory.DatabaseClusterGVK(), "")
	if err != nil {
		return nil, err
	}
	for i := range dcs {
		if st, _, _ := unstructured.NestedString(dcs[i].Object, "status", "status"); st != statusReady {
			pending = append(pending, fmt.Sprintf("DatabaseCluster %s/%s: %s", dcs[i].GetNamespace(), dcs[i].GetName(), orNone(st)))
		}
	}
	for _, cr := range l.PerconaCRs {
		u, err := kube.Get(ctx, sc.Client, cr.GroupVersionKind(), cr.Namespace, cr.Name)
		if apierrors.IsNotFound(err) {
			return nil, steps.StopWaiting(fmt.Errorf("%w: the database %s %s is gone", report.ErrVerification, cr.Kind, cr.Key()))
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", cr, err)
		}
		if st, _, _ := unstructured.NestedString(u.Object, "status", "state"); st != statusReady {
			pending = append(pending, fmt.Sprintf("%s %s: %s", cr.Kind, cr.Key(), orNone(st)))
		}
	}
	return pending, nil
}

func orNone(s string) string {
	if s == "" {
		return "no status yet"
	}
	return s
}

func available(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable {
			return c.Status == corev1.ConditionTrue && d.Status.UpdatedReplicas == d.Status.Replicas
		}
	}
	return false
}

// v1APIAnswers asks v1's API for its settings, through the API server's
// proxy to its Service: it needs no login.
func (r *rollback) v1APIAnswers(ctx context.Context, c client.Reader, cs kubernetes.Interface) error {
	v1Service := names.V1(names.ServerService)
	svc := &corev1.Service{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: r.o.SystemNamespace, Name: v1Service}, svc); err != nil {
		return fmt.Errorf("read Service %s/%s: %w", r.o.SystemNamespace, v1Service, err)
	}
	if len(svc.Spec.Ports) == 0 {
		return fmt.Errorf("the Service %s/%s has no port", r.o.SystemNamespace, v1Service)
	}
	p := svc.Spec.Ports[0]
	scheme := "http"
	if strings.Contains(p.Name, "https") || p.Port == 443 {
		scheme = "https"
	}
	if _, err := cs.CoreV1().Services(r.o.SystemNamespace).ProxyGet(scheme, v1Service, fmt.Sprint(p.Port), v1SettingsPath, nil).DoRaw(ctx); err != nil {
		return fmt.Errorf("GET %s: %w", v1SettingsPath, err)
	}
	return nil
}

// verifyPods checks that no pod of a database was replaced or restarted
// since switch took its snapshot. Only the pods of the databases count:
// their names start with the name of their Percona custom resource. The
// operators' pods are replaced when OLM installs them again.
func verifyPods(ctx context.Context, c client.Reader, l *state.Ledger) error {
	if l.SwitchSnapshot == nil {
		return nil
	}
	var problems []string
	for _, p := range l.SwitchSnapshot.Pods {
		if !isDatabasePod(l, p) {
			continue
		}
		pod := &corev1.Pod{}
		err := c.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: p.Name}, pod)
		switch {
		case ignoreGone(err) == nil && err != nil:
			if replaced, err := ownerKept(ctx, c, p); err != nil {
				return err
			} else if replaced {
				problems = append(problems, fmt.Sprintf("pod %s/%s was replaced", p.Namespace, p.Name))
			}
			continue
		case err != nil:
			return fmt.Errorf("read pod %s/%s: %w", p.Namespace, p.Name, err)
		case pod.UID != p.UID:
			problems = append(problems, fmt.Sprintf("pod %s/%s was replaced", p.Namespace, p.Name))
			continue
		}
		for _, s := range pod.Status.ContainerStatuses {
			if was, ok := p.Restarts[s.Name]; ok && s.RestartCount > was {
				problems = append(problems, fmt.Sprintf("container %s of pod %s/%s restarted %d times", s.Name, p.Namespace, p.Name, s.RestartCount-was))
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: since switch started, %s", report.ErrVerification, strings.Join(problems, "; "))
	}
	return nil
}

// isDatabasePod reports whether p is a pod of a database of the ledger.
func isDatabasePod(l *state.Ledger, p state.PodRecord) bool {
	return slices.ContainsFunc(l.PerconaCRs, func(cr state.PerconaCRRecord) bool {
		return cr.Namespace == p.Namespace && strings.HasPrefix(p.Name, cr.Name+"-")
	})
}

// ownerKept reports whether the StatefulSet or ReplicaSet that a pod gone
// was of still exists: the pod was then replaced, while the pod of a Job,
// say of a backup, is gone for good.
func ownerKept(ctx context.Context, c client.Reader, p state.PodRecord) (bool, error) {
	i := strings.LastIndex(p.Name, "-")
	if i < 0 {
		return false, nil
	}
	owner := types.NamespacedName{Namespace: p.Namespace, Name: p.Name[:i]}
	for _, obj := range []client.Object{&appsv1.StatefulSet{}, &appsv1.ReplicaSet{}} {
		err := c.Get(ctx, owner, obj)
		if err == nil {
			return true, nil
		}
		if ignoreGone(err) != nil {
			return false, fmt.Errorf("read %s: %w", owner, err)
		}
	}
	return false, nil
}
