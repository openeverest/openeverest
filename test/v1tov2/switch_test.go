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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// TestSwitch switches the installation to v2 in one run (switch-smoke),
// after plan and prepare. No database pod is replaced or restarted, the
// custom resources, PVCs and Services keep their UIDs and addresses, the
// databases stay ready and no write fails or is lost, nothing changes but
// what switch is to change, v2 and its providers run, and v1's accounts
// log in to v2 with their v1 passwords. With PSMDB taken over by an
// operator one minor ahead of v1's (op-minor-plus-one/psmdb), the
// cluster runs on that operator's CRDs, at its crVersion.
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestSwitch(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneSwitch)
	testSwitch(t, nil)
}

// TestSwitchInterrupted crashes switch after each of its steps in turn,
// resuming it each time, then checks what TestSwitch checks
// (interrupt-resume).
//
//nolint:paralleltest // The tests share one installation, and run in turn.
func TestSwitchInterrupted(t *testing.T) {
	framework.Lane(t, cfg, framework.LaneSwitchInterrupted)
	// Not after the last: the final run must have a step to resume.
	all := ledger.SwitchSteps()
	testSwitch(t, all[:len(all)-1])
}

// testSwitch prepares the migration, then switches, crashing after each
// step of crashAfter first.
func testSwitch(t *testing.T, crashAfter []string) {
	t.Helper()
	ctx := context.Background()
	tool := newTool(t)
	ignore := prepareMigration(ctx, t, tool)
	lock, _, err := planfile.ReadLock(tool.Workdir)
	require.NoError(t, err)

	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)

	switched := t.Run("switch", func(t *testing.T) {
		for _, id := range crashAfter {
			res, err := tool.RunEnv(ctx, []string{framework.FaultEnv("crash-after:switch/" + id)},
				append([]string{"switch", "--yes", "--break-lock"}, ignore...)...,
			)
			require.NoError(t, err)
			writeArtifact(t, "switch-"+id+".txt", res.Stdout+res.Stderr)
			require.Equal(t, 137, res.ExitCode, "crash after %s: %s", id, res.String())
		}
		res, err := tool.Run(ctx, append([]string{"switch", "--yes", "--break-lock"}, ignore...)...)
		require.NoError(t, err)
		writeArtifact(t, "switch.txt", res.Stdout+res.Stderr)
		require.Equal(t, 0, res.ExitCode, res.String())
		if len(crashAfter) > 0 {
			assert.Contains(t, res.Stdout, "Resuming", res.Stdout)
		}
		p, err := state.NewStore(cluster.Client, framework.SystemNamespace).Load(ctx)
		require.NoError(t, err)
		assert.Equal(t, state.StateSwitched, p.State)
	})
	if !switched {
		writers.Stop()
		return
	}

	t.Run("databases untouched", func(t *testing.T) {
		require.NoError(t, installation.WaitReady(ctx, cluster, 5*time.Minute))
		require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
		stats := writers.Stop()
		framework.CheckOutages(t, installation.Databases, stats, framework.NoOutage)
		require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
		framework.AssertUnchanged(ctx, t, before, framework.KeptAll, switchChanges()...)
		after, err := framework.TakeSnapshot(ctx, cluster, installation.Databases, installation.Rows)
		require.NoError(t, err)
		for key, d := range before.Databases.Databases {
			assert.Equal(t, d.CRVersion, after.Databases[key].CRVersion, "%s: crVersion", key)
		}
	})

	t.Run("v2 runs", func(t *testing.T) {
		checkV2Runs(ctx, t, lock)
	})

	t.Run("v1 accounts log in to v2", func(t *testing.T) {
		require.NoError(t, loginV2(ctx, "admin", framework.AdminPassword), "admin")
		for _, a := range installation.Accounts {
			require.NoError(t, loginV2(ctx, a.Username, a.Password), a.Username)
		}
		require.Error(t, loginV2(ctx, "admin", "not-"+framework.AdminPassword), "a wrong password is refused")
	})

	t.Run("operator one minor ahead", func(t *testing.T) {
		checkOperatorTakeover(ctx, t, tool.Workdir, lock)
	})
}

// prepareMigration plans and prepares the migration of the installation,
// leaving out the databases no provider release takes over yet, and
// returns the arguments that ignore the blockers the suite can't lift.
func prepareMigration(ctx context.Context, t *testing.T, tool *framework.Tool) []string {
	t.Helper()
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))
	var ignore []string
	if installation.PMM {
		// No release of monitoring-pmm is stamped for a contract yet
		// (openeverest/monitoring-pmm#27).
		ignore = []string{"--ignore-blocker", string(assess.NoMonitoringRelease)}
	}
	if engines := unplannable(); len(engines) > 0 {
		removeDatabases(ctx, t, engines)
	}
	require.NotEmpty(t, installation.Databases)
	coreArgs, _ := coreChartArgs(ctx, t, t.TempDir())
	res, err := tool.Run(ctx, slices.Concat([]string{"plan"}, coreArgs, ignore)...)
	require.NoError(t, err)
	writeArtifact(t, "plan.txt", res.Stdout+res.Stderr)
	require.Equal(t, 0, res.ExitCode, res.String())
	res, err = tool.Run(ctx, append([]string{"prepare", "--take-backups", "--backup-timeout", "20m"}, ignore...)...)
	require.NoError(t, err)
	writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
	require.Equal(t, 0, res.ExitCode, res.String())
	return ignore
}

// v1Namespaces are the namespaces v1's release renders besides the system
// one, which switch deletes when they hold nothing else.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var v1Namespaces = []string{"everest-olm", "everest-monitoring"}

// perconaGroups are the API groups of the Percona operators' resources.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a slice.
var perconaGroups = []string{"pxc.percona.com", "psmdb.percona.com", "pgv2.percona.com"}

// switchChanges are the changes switch makes. Everything else must stay
// as it was: in the DB namespaces, the StatefulSets, Services, PVCs and
// the databases' own Secrets above all.
func switchChanges() []framework.Allow {
	sys := framework.SystemNamespace
	dbNamespaces := installation.V1.DBNamespaces()
	allow := make([]framework.Allow, 0, 8+2*len(v1Namespaces)+(8+len(perconaGroups))*len(dbNamespaces))
	allow = append(allow, []framework.Allow{
		{Namespace: sys, Why: "v1's control plane goes, v2's and the providers' come, with the migration's records"},
		{Kind: "Namespace", Name: sys, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: "disowned from v1's release"},
		{
			Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Changes: []framework.Change{framework.Created, framework.Changed},
			Why: "v2's CRDs, and the providers' operators' CRDs applied over v1's",
		},
		{Group: "apiregistration.k8s.io", Kind: "APIService", Why: "OLM's packageserver goes; v2's groups come"},
		{Group: "admissionregistration.k8s.io", Why: "v1's webhooks go, v2's and the providers' come"},
		{Group: "rbac.authorization.k8s.io", Kind: "ClusterRole*", Why: "v1's and OLM's go, v2's and the providers' come"},
		{Group: "operators.coreos.com", Why: "OLM and the operators it installed go"},
		{Group: "*.openeverest.io", Changes: []framework.Change{framework.Created}, Why: "v2's objects: Providers, storages, monitoring destinations"},
		{
			Group: ledger.V1Group, Parts: []string{framework.PartFinalizers, framework.PartOwnerReferences},
			Why: "detach and owner-audit: v1's objects, cluster-scoped ones too, stay until finalize, without v1's finalizers",
		},
		{
			Group: "networking.k8s.io", Kind: "IPAddress", Changes: []framework.Change{framework.Created, framework.Deleted},
			Why: "the cluster IPs of the Services that go and come; the databases' keep theirs (KeptAll)",
		},
	}...)
	for _, ns := range v1Namespaces {
		allow = append(allow,
			framework.Allow{Namespace: ns, Why: "rendered by v1's release"},
			framework.Allow{Kind: "Namespace", Name: ns, Why: "rendered by v1's release: deleted, or disowned"},
		)
	}
	for _, ns := range dbNamespaces {
		allow = append(allow,
			framework.Allow{Kind: "Namespace", Name: ns, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: "disowned from v1's release"},
			framework.Allow{
				Kind: "Secret", Namespace: ns, Parts: []string{framework.PartLabels, framework.PartAnnotations, framework.PartOwnerReferences},
				Why: "owner-audit: the credentials get v2's labels and annotations, and lose their owner references to v1's objects",
			},
			framework.Allow{
				Kind: "Secret", Namespace: ns, Name: "sh.helm.release.v1.*", Changes: []framework.Change{framework.Deleted},
				Why: "the records of v1's DB namespace release",
			},
			framework.Allow{Kind: "Secret", Namespace: ns, Changes: []framework.Change{framework.Created}, Why: "create-storages: v2's credentials"},
			framework.Allow{
				Group: "rbac.authorization.k8s.io", Namespace: ns, Changes: []framework.Change{framework.Created, framework.Deleted},
				Why: "v1's and OLM's go, v2's come",
			},
			framework.Allow{Kind: "ServiceAccount", Namespace: ns, Changes: []framework.Change{framework.Created, framework.Deleted}, Why: "the v1 operators' go"},
			framework.Allow{
				Namespace: ns, Name: "percona-*-operator*", Changes: []framework.Change{framework.Deleted},
				Why: "the v1 operators: their Deployments, ReplicaSets and Services",
			},
		)
		for _, g := range perconaGroups {
			allow = append(allow, framework.Allow{
				Group: g, Namespace: ns, Parts: []string{framework.PartSpec, framework.PartFinalizers, framework.PartOwnerReferences},
				Why: "pin-init-images pins the init image; detach removes the backup-deleting finalizers; owner-audit, the owner references to v1's DatabaseClusters",
			})
		}
	}
	return allow
}

// checkV2Runs checks that v2's core release is deployed, its server and
// controller available, each provider registered, and no v1 release left.
func checkV2Runs(ctx context.Context, t *testing.T, lock *planfile.Lock) {
	t.Helper()
	ns := framework.SystemNamespace
	records, err := helmx.Records(ctx, cluster.Client, ns, lock.Core.Release)
	require.NoError(t, err)
	require.NotEmpty(t, records)
	last := helmx.Latest(records)
	require.NotEmpty(t, last)
	assert.Equal(t, 2, last[0].Major(), "the core release is v2's")
	assert.Equal(t, "deployed", last[0].Status)
	for _, name := range []string{"everest-server", "everest-controller"} {
		d := &appsv1.Deployment{}
		require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, d))
		assert.Positive(t, d.Status.AvailableReplicas, name)
	}
	for _, c := range lock.Extensions {
		if c.ProviderName == "" {
			continue
		}
		_, err := kube.Get(ctx, cluster.Client, providerGVK, "", c.ProviderName)
		require.NoError(t, err, "Provider %s", c.ProviderName)
	}
	v1Releases, err := helmx.DiscoverV1Releases(ctx, cluster.Client, ns, "", installation.V1.DBNamespaces())
	if err == nil {
		assert.Empty(t, v1Releases.All(), "no v1 release is left")
	}
}

var providerGVK = schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1alpha1", Kind: "Provider"} //nolint:gochecknoglobals // read-only

// loginV2 logs in to the v2 API as user, with the password grant, through
// the server's Service that switch kept.
func loginV2(ctx context.Context, user, password string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kubectl", "--context", cluster.Context, //nolint:gosec // the suite's cluster.
		"-n", framework.SystemNamespace, "port-forward", "svc/everest", ":8080",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	sc := bufio.NewScanner(stdout)
	port := ""
	for port == "" && sc.Scan() {
		if m := regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`).FindStringSubmatch(sc.Text()); m != nil {
			port = m[1]
		}
	}
	if port == "" {
		return errors.New("port-forward to the v2 API: no port")
	}
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	body, err := json.Marshal(map[string]string{"grant_type": "password", "username": user, "password": password})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+"/v1/auth/token", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("log in to v2 as %s: %s: %s", user, resp.Status, b)
	}
	var out struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // OAuth 2's name.
	}
	if err := json.Unmarshal(b, &out); err != nil || out.AccessToken == "" {
		return fmt.Errorf("log in to v2 as %s: no access token: %s", user, b)
	}
	return nil
}

// checkOperatorTakeover checks, for each provider, that the operator runs
// at the version the lockfile records, and that the CRDs in the cluster
// are those it bundles: an operator a minor ahead of v1's, as PSMDB's,
// runs the clusters on its CRDs, at their crVersion (which the
// "databases untouched" checks).
func checkOperatorTakeover(ctx context.Context, t *testing.T, workdir string, lock *planfile.Lock) {
	t.Helper()
	var deployments appsv1.DeploymentList
	require.NoError(t, cluster.Client.List(ctx, &deployments))
	for _, c := range lock.Extensions {
		if c.OperatorVersion == "" {
			continue
		}
		op := strings.TrimPrefix(c.OperatorVersion, "v")
		running := 0
		for _, d := range deployments.Items {
			for _, ctr := range d.Spec.Template.Spec.Containers {
				if strings.Contains(ctr.Image, operatorImages[inventory.Engine(c.Extension)]+":") {
					assert.True(t, strings.HasSuffix(ctr.Image, ":"+op) || strings.HasSuffix(ctr.Image, ":v"+op),
						"%s/%s runs %s, not operator %s", d.Namespace, d.Name, ctr.Image, op,
					)
					running++
				}
			}
		}
		assert.Equal(t, 1, running, "%s: one operator runs", c.Extension)

		ch, err := helmx.LoadArchive(c.Path(workdir), c.ArchiveSHA256)
		require.NoError(t, err)
		n := 0
		for _, f := range ch.CRDObjects() {
			var want apiextensionsv1.CustomResourceDefinition
			if err := yaml.Unmarshal(f.File.Data, &want); err != nil || want.Name == "" {
				continue
			}
			u, err := kube.Get(ctx, cluster.Client, crdGVK, "", want.Name)
			require.NoError(t, err, want.Name)
			var got apiextensionsv1.CustomResourceDefinition
			require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &got))
			for i, v := range want.Spec.Versions {
				require.Greater(t, len(got.Spec.Versions), i, want.Name)
				assert.True(t, equality.Semantic.DeepEqual(v.Schema, got.Spec.Versions[i].Schema),
					"%s %s is the operator %s's", want.Name, v.Name, op,
				)
			}
			n++
		}
		t.Logf("%s: operator %s runs, on its %d CRDs", c.Chart, op, n)
	}
}

// operatorImages are the image repositories of the Percona operators.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var operatorImages = map[inventory.Engine]string{
	inventory.EnginePXC:        "percona/percona-xtradb-cluster-operator",
	inventory.EnginePSMDB:      "percona/percona-server-mongodb-operator",
	inventory.EnginePostgreSQL: "percona/percona-postgresql-operator",
}

var crdGVK = apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition") //nolint:gochecknoglobals // read-only
