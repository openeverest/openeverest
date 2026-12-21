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

	"helm.sh/helm/v3/pkg/postrender"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// The Deployments of the v2 core chart.
const (
	serverDeployment     = "everest-server"
	controllerDeployment = "everest-controller"
)

func providerGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1alpha1", Kind: "Provider"}
}

// coreRelease returns the name of the core release: the lockfile's, or
// the system namespace's, as everestctl names it.
func (s *switcher) coreRelease(lock *planfile.Lock) string {
	if lock != nil && lock.Core.Release != "" {
		return lock.Core.Release
	}
	return s.o.SystemNamespace
}

// recordedV2 returns the UIDs of the records of the releases switch
// installed: helmx leaves those to upgrade, rather than recover.
func recordedV2(l *state.Ledger) []types.UID {
	var out []types.UID
	for _, r := range l.V2Releases {
		for _, rec := range r.Records {
			out = append(out, rec.UID)
		}
	}
	return out
}

// installRelease installs chart c as release in namespace, from the work
// directory, and records it in the ledger.
func (s *switcher) installRelease(ctx context.Context, sc *steps.Context, c planfile.ChartLock, release, namespace string,
	values map[string]any, pr postrender.PostRenderer,
) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	if err := planfile.VerifyChart(sc.Workdir, c); err != nil {
		return err
	}
	hc, err := helmx.New(sc.REST, sc.Out.Log().Printf)
	if err != nil {
		return err
	}
	// Recorded before Helm writes anything, so that rollback knows the
	// release even when switch stops before Helm wrote its record.
	if err := recordInstalling(ctx, sc, c, release, namespace); err != nil {
		return err
	}
	sc.Out.Actionf("install %s %s as %s/%s (waits up to %s)", c.Chart, c.Version, namespace, release, s.o.installTimeout())
	res, err := hc.Install(ctx, helmx.ChartSource{Archive: c.Path(sc.Workdir), SHA256: c.ArchiveSHA256}, helmx.InstallOpts{
		Release:         release,
		Namespace:       namespace,
		Values:          values,
		PostRender:      pr,
		Wait:            true,
		Timeout:         s.o.installTimeout(),
		CreateNamespace: namespace != s.o.SystemNamespace,
		Recorded:        recordedV2(l),
	})
	if err != nil {
		return err
	}
	if res.Recovered != "" {
		sc.Out.Actionf("%s", res.Recovered)
	}
	if res.Upgraded {
		sc.Out.Actionf("the release was installed already: applied it again")
	}
	return sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		rec := state.ReleaseRecord{
			Name: release, Namespace: namespace, Revision: res.Record.Revision,
			Chart: res.Record.Chart, Version: res.Record.Version, Status: res.Record.Status,
		}
		if i := slices.IndexFunc(l.V2Releases, func(r state.ReleaseRecord) bool { return r.Name == release && r.Namespace == namespace }); i >= 0 {
			rec.Records = l.V2Releases[i].Records
		}
		if !slices.ContainsFunc(rec.Records, func(r kube.ObjRef) bool { return r.UID == res.Record.Secret.UID }) {
			rec.Records = append(rec.Records, res.Record.Secret)
		}
		l.AddV2Release(rec)
		return nil
	})
}

// recordInstalling records in the ledger, ahead of the install, that
// switch installs chart c as release in namespace, unless it is recorded
// already.
func recordInstalling(ctx context.Context, sc *steps.Context, c planfile.ChartLock, release, namespace string) error {
	ch, err := loadChart(sc, c)
	if err != nil {
		return err
	}
	return sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		if slices.ContainsFunc(l.V2Releases, func(r state.ReleaseRecord) bool { return r.Name == release && r.Namespace == namespace }) {
			return nil
		}
		l.AddV2Release(state.ReleaseRecord{
			Name: release, Namespace: namespace, Chart: ch.Metadata.Name, Version: ch.Metadata.Version, Status: "pending-install",
		})
		return nil
	})
}

// installCore installs the v2 core chart from the work directory, in the
// system namespace, with the values of v1 that the v2 chart shares. The
// release leaves out what the chart renders that switch keeps from v1 and
// that exists, the platform objects create-platform handed over above
// all: Helm would refuse to install over them.
func (s *switcher) installCore(ctx context.Context, sc *steps.Context) error {
	if sc.Lock == nil {
		return errors.New("no lockfile")
	}
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	v1, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	values, dropped := coreValues(v1)
	if len(dropped) > 0 {
		sc.Out.Actionf("v1 values v2 doesn't take: %s", strings.Join(dropped, ", "))
	}
	releases, err := s.renderV2(ctx, sc, l)
	if err != nil {
		return err
	}
	drop, err := s.coreDrop(ctx, sc, l, releases)
	if err != nil {
		return err
	}
	for _, m := range drop {
		sc.Out.Actionf("leave %s out of the core release: kept from v1", m)
	}
	return s.installRelease(ctx, sc, sc.Lock.Core, s.coreRelease(sc.Lock), s.o.SystemNamespace, values, helmx.Drop(drop...))
}

// verifyCore checks that the v2 server and controller run, and that the
// system namespace is the one v1 ran in.
func (s *switcher) verifyCore(ctx context.Context, sc *steps.Context) error {
	if err := s.systemNamespaceKept(ctx, sc); err != nil {
		return err
	}
	for _, name := range []string{serverDeployment, controllerDeployment} {
		d := &appsv1.Deployment{}
		if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: name}, d); err != nil {
			return fmt.Errorf("read the Deployment %s/%s: %w", s.o.SystemNamespace, name, err)
		}
		if !available(d) {
			return fmt.Errorf("the Deployment %s/%s isn't available", s.o.SystemNamespace, name)
		}
	}
	return nil
}

// systemNamespaceKept checks that the system namespace is the one prepare
// recorded: v1 salted the password hashes with its UID.
func (s *switcher) systemNamespaceKept(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	ns := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: s.o.SystemNamespace}, ns); err != nil {
		return fmt.Errorf("read the namespace %s: %w", s.o.SystemNamespace, err)
	}
	if l.SystemNamespaceUID != "" && ns.UID != l.SystemNamespaceUID {
		return fmt.Errorf("%w: the namespace %s was recreated (UID %s, was %s): the v1 passwords can't be checked any more",
			report.ErrVerification, s.o.SystemNamespace, ns.UID, l.SystemNamespaceUID,
		)
	}
	return nil
}

func available(d *appsv1.Deployment) bool {
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// providerOrder is the order the providers are installed in; monitoring
// comes last.
func providerOrder() []string {
	return []string{string(inventory.EnginePXC), string(inventory.EnginePSMDB), string(inventory.EnginePostgreSQL)}
}

// extensionsInOrder returns the extensions of lock in install order.
func extensionsInOrder(lock *planfile.Lock) []planfile.ChartLock {
	out := slices.Clone(lock.Extensions)
	rank := func(c planfile.ChartLock) int {
		if i := slices.Index(providerOrder(), c.Extension); i >= 0 {
			return i
		}
		return len(providerOrder())
	}
	slices.SortStableFunc(out, func(a, b planfile.ChartLock) int { return rank(a) - rank(b) })
	return out
}

// installProviders installs the providers the lockfile records, and
// monitoring if it records it, each from the work directory. Their
// operators watch every namespace: each takes the clusters of its engine
// over as soon as it starts, with the spec v1 left. So no other Percona
// operator may run by then.
func (s *switcher) installProviders(ctx context.Context, sc *steps.Context) error {
	if sc.Lock == nil {
		return errors.New("no lockfile")
	}
	ns := s.o.providersNamespace()
	if err := s.noOperators(ctx, sc, isProviderOperator(sc.Lock, ns)); err != nil {
		return err
	}
	for _, c := range extensionsInOrder(sc.Lock) {
		if err := s.installRelease(ctx, sc, c, c.Release, ns, nil, nil); err != nil {
			return err
		}
		if c.ProviderName == "" {
			continue
		}
		if err := s.wait(ctx, sc, "the Provider "+c.ProviderName, time.Minute, func(ctx context.Context) (bool, string, error) {
			p := &unstructured.Unstructured{}
			p.SetGroupVersionKind(providerGVK())
			err := sc.Client.Get(ctx, client.ObjectKey{Name: c.ProviderName}, p)
			if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
				return false, "not created yet", nil
			}
			return err == nil, "", err
		}); err != nil {
			return err
		}
	}
	return nil
}

// verifyProviders checks that each engine's operator is the v2 one, alone.
func (s *switcher) verifyProviders(ctx context.Context, sc *steps.Context) error {
	ns := s.o.providersNamespace()
	others, err := operatorPods(ctx, sc.Client, isProviderOperator(sc.Lock, ns))
	if err != nil {
		return err
	}
	if len(others) > 0 {
		return fmt.Errorf("the Percona operators run besides the providers': %s", strings.Join(others, ", "))
	}
	var pods corev1.PodList
	if err := sc.Client.List(ctx, &pods, client.InNamespace(ns)); err != nil {
		return err
	}
	ours := isProviderOperator(sc.Lock, ns)
	running := make(map[inventory.Engine]int)
	for i := range pods.Items {
		if p := &pods.Items[i]; ours(p) && p.Status.Phase == corev1.PodRunning {
			running[operatorEngine(p)]++
		}
	}
	for _, c := range sc.Lock.Extensions {
		e := inventory.Engine(c.Extension)
		if _, ok := operatorRepositories()[e]; !ok || c.OperatorVersion == "" {
			continue
		}
		if running[e] == 0 {
			return fmt.Errorf("no operator of %s %s runs in %s", e, c.OperatorVersion, ns)
		}
	}
	return nil
}
