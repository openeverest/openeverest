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

//go:build e2e

package v1tov2_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// wantMonitoring is the oldest monitoring-pmm release the tool may choose
// to take v1's PMM 3 monitoring over: the first built for OpenEverest v2
// (openeverest/monitoring-pmm#27). Newer releases may come.
const wantMonitoring = "0.1.2"

// The monitoring kinds the scenarios check.
//
//nolint:gochecknoglobals // constants.
var (
	monitoringDestinationGVK = schema.GroupVersionKind{Group: "monitoring.openeverest.io", Version: "v1alpha1", Kind: "MonitoringDestination"}
	monitoringBindingGVK     = schema.GroupVersionKind{Group: "monitoring.openeverest.io", Version: "v1alpha1", Kind: "MonitoringBinding"}
	monitoringClassGVK       = schema.GroupVersionKind{Group: "monitoring.openeverest.io", Version: "v1alpha1", Kind: "MonitoringClass"}
)

// monitoredDatabases returns the databases of the installation that v1
// monitors with PMM.
func monitoredDatabases() []*framework.Database {
	var out []*framework.Database
	for _, d := range installation.Databases {
		if d.MonitoringConfig != "" {
			out = append(out, d)
		}
	}
	return out
}

// monitoringLock returns the chart of monitoring-pmm the lock pins, nil
// when it pins none.
func monitoringLock(lock *planfile.Lock) *planfile.ChartLock {
	i := slices.IndexFunc(lock.Extensions, func(c planfile.ChartLock) bool { return c.Extension == string(providers.PMM) })
	if i < 0 {
		return nil
	}
	return &lock.Extensions[i]
}

// checkMonitoringPlanned checks that the plan takes the monitoring of each
// monitored database over, rather than dropping it: the lock pins
// monitoring-pmm at wantMonitoring or newer, the plan has the
// MonitoringDestination of each MonitoringConfig in use, and the Instance
// of each monitored database lists it.
func checkMonitoringPlanned(t *testing.T, lock *planfile.Lock, p *planfile.Plan) {
	t.Helper()
	monitored := monitoredDatabases()
	pmm := monitoringLock(lock)
	if len(monitored) == 0 {
		assert.Nil(t, pmm, "no database is monitored, yet the lock pins monitoring-pmm")
		return
	}
	if assert.NotNil(t, pmm, "the lock pins no monitoring-pmm, though databases are monitored") {
		assert.Equal(t, "monitoring-pmm", pmm.Release)
		v, err := semver.Parse(pmm.Version)
		if assert.NoError(t, err, "version of monitoring-pmm") {
			assert.True(t, v.GTE(semver.MustParse(wantMonitoring)), "chose monitoring-pmm %s, older than %s", pmm.Version, wantMonitoring)
		}
		t.Logf("the plan installs monitoring-pmm %s (contract %s)", pmm.Version, pmm.ContractVersion)
	}
	dests := make(map[string]bool, len(p.MonitoringDestinations))
	for _, d := range p.MonitoringDestinations {
		dests[d.GetNamespace()+"/"+d.GetName()] = true
	}
	instances := make(map[string]*unstructured.Unstructured, len(p.Instances))
	for _, in := range p.Instances {
		instances[in.GetNamespace()+"/"+in.GetName()] = in
	}
	for _, d := range monitored {
		assert.True(t, dests[d.Namespace+"/"+d.MonitoringConfig], "%s: the plan has no MonitoringDestination %s", d.Key(), d.MonitoringConfig)
		in, ok := instances[d.Key()]
		if !assert.True(t, ok, "%s: the plan has no Instance", d.Key()) {
			continue
		}
		assert.Equal(t, []string{d.MonitoringConfig}, destinationRefs(in), "%s: the Instance sends to the destination of its MonitoringConfig", d.Key())
	}
}

// destinationRefs returns the MonitoringDestinations an Instance lists in
// spec.monitoring.destinations.
func destinationRefs(in *unstructured.Unstructured) []string {
	dests, _, _ := unstructured.NestedSlice(in.Object, "spec", "monitoring", "destinations")
	out := make([]string, 0, len(dests))
	for _, d := range dests {
		m, _ := d.(map[string]any)
		name, _, _ := unstructured.NestedString(m, "destinationRef", "name")
		out = append(out, name)
	}
	return out
}

// helmRelease is an entry of helm list -o json.
type helmRelease struct {
	Name   string `json:"name"`
	Chart  string `json:"chart"`
	Status string `json:"status"`
}

// checkMonitoringSwitched checks, after switch, that monitoring-pmm is
// installed at the release the lock pins, with its pmm MonitoringClass,
// and that each MonitoringDestination of the plan becomes Ready: the
// controller of monitoring-pmm reaches the PMM server with the credentials
// converted from v1, and finds PMM 3.
func checkMonitoringSwitched(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	if len(monitoredDatabases()) == 0 {
		return
	}
	lock, _, err := planfile.ReadLock(tool.Workdir)
	require.NoError(t, err, "read the lock")
	pmm := monitoringLock(lock)
	require.NotNil(t, pmm, "the lock pins no monitoring-pmm, though databases are monitored")

	out, err := cluster.Helm(ctx, "list", "-n", framework.SystemNamespace, "--filter", "^"+pmm.Release+"$", "-o", "json")
	require.NoError(t, err)
	var releases []helmRelease
	require.NoError(t, json.Unmarshal([]byte(out), &releases), out)
	if assert.Len(t, releases, 1, "switch installed no Helm release %s in %s", pmm.Release, framework.SystemNamespace) {
		assert.Equal(t, "monitoring-pmm-"+pmm.Version, releases[0].Chart)
		assert.Equal(t, "deployed", releases[0].Status)
	}
	_, err = framework.Get(ctx, cluster.Client, monitoringClassGVK, "", "pmm")
	require.NoError(t, err, "monitoring-pmm installed no pmm MonitoringClass")

	p := readPlan(t, tool)
	for _, d := range p.MonitoringDestinations {
		key := d.GetNamespace() + "/" + d.GetName()
		var dest *unstructured.Unstructured
		err := framework.Eventually(ctx, 5*time.Minute, 5*time.Second, "MonitoringDestination "+key+" Ready", func() error {
			var err error
			dest, err = framework.Get(ctx, cluster.Client, monitoringDestinationGVK, d.GetNamespace(), d.GetName())
			if err != nil {
				return err
			}
			if !conditionTrue(dest, "Ready") {
				return fmt.Errorf("MonitoringDestination %s isn't Ready: %s", key, conditionMessage(dest, "Ready"))
			}
			return nil
		})
		require.NoError(t, err)
		version, _, _ := unstructured.NestedString(dest.Object, "status", "serverVersion")
		t.Logf("MonitoringDestination %s is Ready, PMM server %s", key, version)
		if v, err := semver.ParseTolerant(version); assert.NoError(t, err, "%s: server version %q", key, version) {
			assert.Equal(t, uint64(3), v.Major, "%s: the e2e PMM server is PMM 3", key)
		}
	}
}

// checkMonitoringTakenOver checks, once the databases are adopted, that v2
// monitors each database v1 did, with the same PMM server: its Instance
// lists the MonitoringDestination converted from its MonitoringConfig, its
// MonitoringBinding is Ready (monitoring-pmm and the provider configured
// pmm-client, and the destination is Ready), and the pmm-client of each of
// its pods is ready, connected to the PMM server and running its
// exporters. want is the PMM server each reported to under v1.
func checkMonitoringTakenOver(ctx context.Context, t *testing.T, want map[string]string) {
	t.Helper()
	for _, d := range monitoredDatabases() {
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		require.NoError(t, err)
		assert.Equal(t, []string{d.MonitoringConfig}, destinationRefs(in), "%s: the Instance sends to the destination of its MonitoringConfig", d.Key())

		err = framework.Eventually(ctx, 5*time.Minute, 5*time.Second, d.Key()+": MonitoringBinding Ready", func() error {
			return bindingReady(ctx, d)
		})
		require.NoError(t, err)

		var connected int
		err = framework.Eventually(ctx, 5*time.Minute, 10*time.Second, d.Key()+": pmm-client connected", func() error {
			var err error
			connected, err = pmmClientsConnected(ctx, d)
			return err
		})
		require.NoError(t, err)
		t.Logf("%s: MonitoringBinding Ready; %d pmm-clients ready, connected to the PMM server and running exporters", d.Key(), connected)

		got, err := pmmServerOf(ctx, d)
		if assert.NoError(t, err) {
			assert.Equal(t, want[d.Key()], got, "%s reports to another PMM server", d.Key())
		}
	}
}

// bindingReady returns nil once the MonitoringBinding of d's Instance and
// its MonitoringDestination is Ready.
func bindingReady(ctx context.Context, d *framework.Database) error {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(monitoringBindingGVK.GroupVersion().WithKind(monitoringBindingGVK.Kind + "List"))
	if err := cluster.Client.List(ctx, l, client.InNamespace(d.Namespace), client.MatchingLabels{
		"core.openeverest.io/instance":          d.Name,
		"monitoring.openeverest.io/destination": d.MonitoringConfig,
	}); err != nil {
		return err
	}
	if len(l.Items) != 1 {
		return fmt.Errorf("%d MonitoringBindings of the Instance and MonitoringDestination %s, want 1", len(l.Items), d.MonitoringConfig)
	}
	b := &l.Items[0]
	if !conditionTrue(b, "Ready") {
		return fmt.Errorf("MonitoringBinding %s isn't Ready: %s (Accepted %s; Configured %s)", b.GetName(),
			conditionMessage(b, "Ready"), conditionMessage(b, "Accepted"), conditionMessage(b, "Configured"),
		)
	}
	return nil
}

// pmmConnected and pmmRunning match what pmm-admin status prints of a
// pmm-agent connected to its PMM server, and of an exporter it runs.
var (
	pmmConnected = regexp.MustCompile(`(?m)^\s*Connected\s*:\s*true\s*$`)
	pmmRunning   = regexp.MustCompile(`(?mi)_exporter\s+running\b`)
)

// pmmClientsConnected returns how many pods of d have a pmm-client
// container, and nil once each has it ready, its pmm-agent connected to
// the PMM server, and an exporter running, as pmm-admin status reports
// them.
func pmmClientsConnected(ctx context.Context, d *framework.Database) (int, error) {
	pods, err := databasePods(ctx, d)
	if err != nil {
		return 0, err
	}
	var errs []error
	n := 0
	for _, p := range pods {
		if !slices.ContainsFunc(p.Spec.Containers, func(c corev1.Container) bool { return c.Name == "pmm-client" }) {
			continue
		}
		n++
		ready := slices.ContainsFunc(p.Status.ContainerStatuses, func(s corev1.ContainerStatus) bool {
			return s.Name == "pmm-client" && s.Ready
		})
		if !ready {
			errs = append(errs, fmt.Errorf("pod %s: pmm-client isn't ready", p.Name))
			continue
		}
		out, err := cluster.Exec(ctx, p.Namespace, p.Name, "pmm-client", "pmm-admin", "status")
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("pod %s: pmm-admin status: %w", p.Name, err))
		case !pmmConnected.MatchString(out):
			errs = append(errs, fmt.Errorf("pod %s: pmm-agent isn't connected to the PMM server:\n%s", p.Name, strings.TrimSpace(out)))
		case !pmmRunning.MatchString(out):
			errs = append(errs, fmt.Errorf("pod %s: pmm-agent runs no exporter:\n%s", p.Name, strings.TrimSpace(out)))
		}
	}
	if n == 0 {
		return 0, fmt.Errorf("no pod of %s has a pmm-client container", d.Key())
	}
	return n, errors.Join(errs...)
}

// databasePods returns the pods of d.
func databasePods(ctx context.Context, d *framework.Database) ([]corev1.Pod, error) {
	sel := client.MatchingLabels{"app.kubernetes.io/instance": d.Name}
	if d.Engine == framework.PostgreSQL {
		sel = client.MatchingLabels{"postgres-operator.crunchydata.com/cluster": d.Name}
	}
	var pods corev1.PodList
	if err := cluster.Client.List(ctx, &pods, client.InNamespace(d.Namespace), sel); err != nil {
		return nil, err
	}
	return pods.Items, nil
}
