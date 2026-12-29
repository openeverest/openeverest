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
	yamlv2 "gopkg.in/yaml.v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	v2accounts "github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/monitoring"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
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
	prepareMigration(ctx, t, tool)
	lock, _, err := planfile.ReadLock(tool.Workdir)
	require.NoError(t, err)

	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)
	platform := capturePlatform(ctx, t)
	crs := capturePerconaCRs(ctx, t)

	switched := t.Run("switch", func(t *testing.T) {
		for _, id := range crashAfter {
			res, err := tool.RunEnv(ctx, []string{framework.FaultEnv("crash-after:switch/" + id)},
				"switch", "--yes", "--break-lock",
			)
			require.NoError(t, err)
			writeArtifact(t, "switch-"+id+".txt", res.Stdout+res.Stderr)
			require.Equal(t, 137, res.ExitCode, "crash after %s: %s", id, res.String())
		}
		res, err := tool.Run(ctx, "switch", "--yes", "--break-lock")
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
		assert.Equal(t, platform, capturePlatform(ctx, t), "v1's platform objects are left as they are, and the server's Service is kept")
		checkOnlyPinned(ctx, t, crs)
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
		checkInitialAdminPassword(ctx, t, platform)
		require.NoError(t, loginV2(ctx, "admin", framework.AdminPassword), "admin")
		for _, a := range installation.Accounts {
			require.NoError(t, loginV2(ctx, a.Username, a.Password), a.Username)
		}
		require.Error(t, loginV2(ctx, "admin", "not-"+framework.AdminPassword), "a wrong password is refused")
		checkRehashed(ctx, t)
	})

	t.Run("operator one minor ahead", func(t *testing.T) {
		checkOperatorTakeover(ctx, t, tool.Workdir, lock)
	})

	t.Run("the server's Service survives a values reset", func(t *testing.T) {
		checkServerServiceKept(ctx, t, tool.Workdir, lock, platform.Service)
	})
}

// checkServerServiceKept checks that the server's Service switch kept is
// v2's controller's and no Helm release's: a helm upgrade of the core
// release with --reset-values, whose values no longer name it, leaves it
// with its UID, cluster IPs and node ports, and it still reaches v2's
// server. The upgrade is rolled back after, so that the release has the
// values switch gave it again.
func checkServerServiceKept(ctx context.Context, t *testing.T, workdir string, lock *planfile.Lock, v1 serviceState) {
	t.Helper()
	ns := framework.SystemNamespace
	svc := &corev1.Service{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "everest"}, svc))
	assert.Equal(t, common.ServerServiceValue, svc.Labels[common.ServerServiceLabel], "v2's controller keeps it")
	assert.NotContains(t, svc.Annotations, "meta.helm.sh/release-name", "no Helm release owns it")
	assert.Nil(t, gitops.Of(svc), "no GitOps controller applies it")
	assert.Equal(t, common.ServerSelectorLabels(), svc.Spec.Selector, "it selects v2's server")

	out, err := cluster.Helm(ctx, "upgrade", lock.Core.Release, lock.Core.Path(workdir), "-n", ns,
		"--reset-values", "--wait", "--timeout", "5m",
	)
	require.NoError(t, err, out)
	t.Cleanup(func() {
		out, err := cluster.Helm(context.WithoutCancel(ctx), "rollback", lock.Core.Release, "-n", ns, "--wait", "--timeout", "5m")
		assert.NoError(t, err, out)
	})
	after := capturePlatform(ctx, t).Service
	assert.Equal(t, v1, after, "the Service keeps its UID, cluster IPs, ports and address")
	require.NoError(t, loginV2(ctx, "admin", framework.AdminPassword), "it reaches v2's server")
}

// prepareMigration plans and prepares the migration of the installation,
// leaving out the databases no provider release takes over yet.
func prepareMigration(ctx context.Context, t *testing.T, tool *framework.Tool) {
	t.Helper()
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))
	// PostgreSQL migrates on a release pinned below the adoption floor
	// (wantPinned), as a user may, until provider-percona-postgresql#152.
	pins, pinned := planPins(ctx, t, tool)
	if engines := unplannable(pins); len(engines) > 0 {
		removeDatabases(ctx, t, engines)
	}
	require.NotEmpty(t, installation.Databases)
	coreArgs, _ := coreChartArgs(ctx, t)
	res, err := tool.Run(ctx, slices.Concat([]string{"plan"}, coreArgs, pinned)...)
	require.NoError(t, err)
	writeArtifact(t, "plan.txt", res.Stdout+res.Stderr)
	require.Equal(t, 0, res.ExitCode, res.String())
	res, err = tool.Run(ctx, "prepare", "--take-backups", "--backup-timeout", "20m")
	require.NoError(t, err)
	writeArtifact(t, "prepare.txt", res.Stdout+res.Stderr)
	require.Equal(t, 0, res.ExitCode, res.String())
}

// v1Namespaces are the namespaces v1's release renders besides the system
// and DB namespaces.
//
//nolint:gochecknoglobals // read-only
var v1Namespaces = []string{"everest-olm", "everest-monitoring"}

// perconaGroups are the API groups of the Percona operators' resources.
//
//nolint:gochecknoglobals // read-only
var perconaGroups = []string{"pxc.percona.com", "psmdb.percona.com", "pgv2.percona.com"}

// perconaClusterKinds are the kinds of the Percona operators' clusters.
//
//nolint:gochecknoglobals // read-only
var perconaClusterKinds = []string{"PerconaXtraDBCluster", "PerconaServerMongoDB", "PerconaPGCluster"}

// named allows changes to the objects of a kind in the system namespace
// whose names match names.
type named struct {
	kind    string
	names   []string
	changes []framework.Change
	why     string
}

// systemNamespaceChanges are the changes switch makes in the system
// namespace, object by object. v1's platform Secrets and ConfigMaps don't
// change: v2 gets its own, under v2's names. The server's Service changes
// only labels and annotations: its UID and addresses are kept, which
// capturePlatform checks too.
func systemNamespaceChanges() []framework.Allow {
	created := []framework.Change{framework.Created}
	deleted := []framework.Change{framework.Deleted}
	// v2 are the objects of v2's core chart, its plugin hub, the providers
	// and monitoring-pmm: v2's own are named openeverest-*, as the names
	// table says.
	v2 := []string{"openeverest-*", "*-plugin-hub*", "provider-*", "monitoring-pmm*"}
	v1Server := []string{
		names.V1(names.ServerDeployment), names.V1(names.ServerDeployment) + "-*", "everest-admin", "everest-admin-role", "everest-admin-role-binding",
	}
	table := []named{
		{
			kind: "Secret", names: []string{"sh.helm.release.v1.*"},
			changes: []framework.Change{framework.Created, framework.Deleted, framework.Replaced},
			why:     "the records of v1's release go, v2's and the providers' come; v2's core release may have v1's name",
		},
		{kind: "Secret", names: []string{state.ManagedBy + "-*"}, changes: []framework.Change{framework.Created, framework.Deleted}, why: "the ledger"},
		{kind: "Secret", names: []string{"webhook-server-cert"}, changes: deleted, why: "v1's operator's webhook certificate"},
		{
			kind: "Secret", names: append([]string{"pxc-webhook-ssl"}, v2...), changes: created,
			why: "v2's JWT key, revoked sessions and tokens, and the webhook certificates of v2's controller, the providers and their operators",
		},
		{kind: "ConfigMap", names: []string{state.ProgressName}, changes: []framework.Change{framework.Changed}, why: "the progress"},
		{kind: "ConfigMap", names: v2, changes: created, why: "v2's RBAC policy and settings, and the providers'"},
		{
			kind: "Service", names: append([]string{"percona-xtradb-cluster-operator"}, v2...), changes: created,
			why: "v2's controller and plugin hub, the providers and their operators, and monitoring-pmm",
		},
		{kind: "Service", names: []string{"everest-operator-*"}, changes: deleted, why: "v1's operator's"},
		{kind: "ServiceAccount", names: v2, changes: created, why: "v2's and the providers'"},
		{kind: "ServiceAccount", names: append([]string{"everest-operator-*"}, v1Server...), changes: deleted, why: "v1's operator's and server's"},
		{kind: "Deployment", names: v2, changes: created, why: "v2's server, controller and plugin hub, the providers and their operators, and monitoring-pmm's controller"},
		{kind: "Deployment", names: []string{names.V1(names.OperatorDeployment)}, changes: deleted, why: "v1's operator"},
		{kind: "Deployment", names: v1Server, changes: deleted, why: "v1's server"},
		{kind: "ReplicaSet", names: v2, changes: created, why: "of v2's Deployments"},
		{kind: "ReplicaSet", names: append([]string{"everest-operator-*"}, v1Server...), changes: deleted, why: "of v1's Deployments"},
		{kind: "PodDisruptionBudget", names: v2, changes: created, why: "v2's controller's"},
		{kind: "Role", names: v2, changes: created, why: "v2's server's and controller's, and monitoring-pmm's leader election"},
		{kind: "Role", names: append([]string{"everest-operator-*"}, v1Server...), changes: deleted, why: "v1's operator's and server's"},
		{kind: "RoleBinding", names: v2, changes: created, why: "v2's server's and controller's, and monitoring-pmm's leader election"},
		{kind: "RoleBinding", names: append([]string{"everest-operator-*"}, v1Server...), changes: deleted, why: "v1's operator's and server's"},
	}
	sys := framework.SystemNamespace
	allow := []framework.Allow{
		{
			Kind: "Service", Namespace: sys, Name: "everest", Parts: []string{framework.PartLabels, framework.PartAnnotations, framework.PartSpec},
			Why: "the server's Service, handed over to v2's controller, which selects v2's server, " + names.V2(names.ServerDeployment) +
				", without Helm's ownership; capturePlatform checks its UID, cluster IPs, ports and address stay",
		},
	}
	for _, n := range table {
		for _, name := range n.names {
			allow = append(allow, framework.Allow{Kind: n.kind, Namespace: sys, Name: name, Changes: n.changes, Why: n.why})
		}
	}
	return allow
}

// switchChanges are the changes switch makes to the cluster, besides those
// to the database objects KeptAll keeps.
func switchChanges() []framework.Allow {
	allow := systemNamespaceChanges()
	allow = append(allow, []framework.Allow{
		{
			Kind: "Namespace", Name: framework.SystemNamespace, Parts: []string{framework.PartLabels, framework.PartAnnotations},
			Why: "disowned from v1's release",
		},
		{
			Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Name: "*.openeverest.io", Changes: []framework.Change{framework.Created},
			Why: "v2's CRDs",
		},
		{
			Group: "apiregistration.k8s.io", Kind: "APIService", Name: "v1.packages.operators.coreos.com", Changes: []framework.Change{framework.Deleted},
			Why: "OLM's packageserver, v1's",
		},
		{
			Group: "apiregistration.k8s.io", Kind: "APIService", Name: "*.openeverest.io", Changes: []framework.Change{framework.Created},
			Why: "v2's groups",
		},
		{Group: "operators.coreos.com", Changes: []framework.Change{framework.Deleted}, Why: "OLM and the operators it installed go"},
		{Group: "*.openeverest.io", Changes: []framework.Change{framework.Created}, Why: "v2's objects: Providers, storages, monitoring destinations"},
		{
			Group: ledger.V1Group, Parts: []string{framework.PartFinalizers, framework.PartOwnerReferences},
			Why: "detach and owner-audit: v1's objects, cluster-scoped ones too, stay until finalize, without v1's finalizers",
		},
		{
			Group: "networking.k8s.io", Kind: "IPAddress", Changes: []framework.Change{framework.Created, framework.Deleted},
			Why: "the cluster IPs of the Services that go and come; the databases' and the server's keep theirs",
		},
	}...)
	allow = append(allow, clusterChanges()...)
	for _, g := range perconaGroups {
		allow = append(allow, framework.Allow{
			Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition", Name: "*." + g,
			Changes: []framework.Change{framework.Created, framework.Changed},
			Why:     "the providers' operators' CRDs, applied over those of v1's operators; v1's own CRDs stay as they are",
		})
	}
	for _, ns := range v1Namespaces {
		allow = append(allow,
			framework.Allow{Namespace: ns, Why: "rendered by v1's release"},
			framework.Allow{Kind: "Namespace", Name: ns, Why: "rendered by v1's release: deleted, or disowned"},
		)
	}
	for _, ns := range installation.V1.DBNamespaces() {
		allow = append(allow, dbNamespaceChanges(ns)...)
	}
	return allow
}

// clusterChanges are the changes switch makes to admission webhooks and
// policies and to cluster RBAC, by name: those of v1, its operators, OLM
// and v1's monitoring go; those of v2, the providers and their operators
// come. The user's are kept.
func clusterChanges() []framework.Allow {
	const admission, rbac = "admissionregistration.k8s.io", "rbac.authorization.k8s.io"
	created := []framework.Change{framework.Created}
	patterns := []string{
		"everest-*", "enginefeatures.everest-*", "openeverest-*", // v1's and v2's
		"provider-*", "service-account-provider-*", "percona-*", // the providers' and the Percona operators'
		"aggregate-olm-*", "olm.og.*", "olm-*", "packageserver-*", "system:controller:operator-lifecycle-manager", // OLM's
		"kube-state-metrics", "vm-operator*", // v1's monitoring's
		"monitoring-pmm*", // monitoring-pmm's controller's
	}
	allow := make([]framework.Allow, 0, 4+len(patterns))
	allow = append(allow, []framework.Allow{
		{Group: admission, Name: "everest-operator-*", Changes: []framework.Change{framework.Deleted}, Why: "v1's operator's webhooks"},
		{Group: admission, Name: names.V2(names.OperatorDeployment) + "-*", Changes: created, Why: "v2's controller's webhooks"},
		{Group: admission, Name: "*.openeverest.io", Changes: created, Why: "v2's admission policies, and the providers' webhooks"},
		{Group: admission, Name: "percona-xtradbcluster-webhook", Changes: created, Why: "the PXC provider's operator's webhook"},
	}...)
	for _, name := range patterns {
		allow = append(allow, framework.Allow{Group: rbac, Kind: "ClusterRole*", Name: name, Why: "v1's, OLM's and v1's monitoring's go; v2's, the providers' and monitoring-pmm's come"})
	}
	return allow
}

// dbNamespaceChanges are the changes switch makes in the DB namespace ns.
func dbNamespaceChanges(ns string) []framework.Allow {
	kinds := []string{"Deployment", "ReplicaSet", "Service", "ServiceAccount", "Role", "RoleBinding"}
	allow := make([]framework.Allow, 0, 4+len(kinds)+(2+len(perconaClusterKinds))*len(perconaGroups))
	allow = append(allow, []framework.Allow{
		{Kind: "Namespace", Name: ns, Parts: []string{framework.PartLabels, framework.PartAnnotations}, Why: "disowned from v1's release"},
		{
			Kind: "Secret", Namespace: ns, Parts: []string{framework.PartLabels, framework.PartAnnotations, framework.PartOwnerReferences},
			Why: "owner-audit: the credentials get v2's labels and annotations, and lose their owner references to v1's objects",
		},
		{
			Kind: "Secret", Namespace: ns, Name: monitoring.TokenSecretName("*"), Changes: []framework.Change{framework.Created},
			Why: "the PMM tokens of v1's MonitoringConfigs, copied for the MonitoringDestinations converted from them",
		},
		{
			Kind: "Secret", Namespace: ns, Name: "sh.helm.release.v1.*", Changes: []framework.Change{framework.Deleted},
			Why: "the records of v1's DB namespace release",
		},
	}...)
	for _, kind := range kinds {
		allow = append(allow, framework.Allow{
			Kind: kind, Namespace: ns, Name: "percona-*", Changes: []framework.Change{framework.Deleted},
			Why: "the v1 operators, and what OLM made for them",
		})
	}
	for _, g := range perconaGroups {
		allow = append(allow,
			framework.Allow{
				Group: g, Kind: "*Backup", Namespace: ns, Parts: []string{framework.PartFinalizers, framework.PartOwnerReferences},
				Why: "detach removes the finalizers that delete the backups' data; owner-audit, the owner references to v1's backups",
			},
			framework.Allow{
				Group: g, Kind: "*Restore", Namespace: ns, Parts: []string{framework.PartFinalizers, framework.PartOwnerReferences},
				Why: "owner-audit removes the owner references to v1's restores",
			},
		)
		for _, kind := range perconaClusterKinds {
			allow = append(allow, framework.Allow{
				Group: g, Kind: kind, Namespace: ns, Parts: []string{framework.PartSpec},
				Why: "pin-init-images pins the init image; checkOnlyPinned checks that nothing else of the spec changes",
			})
		}
	}
	return allow
}

// platformState is what switch must keep of the platform objects: v1's
// Secrets and ConfigMaps as they are, byte for byte, and the UID, cluster
// IPs, ports and load balancer address of the server's Service.
type platformState struct {
	Objects map[string]platformObject
	Service serviceState
}

// platformObject is a platform Secret or ConfigMap, all but what the API
// server sets: its resourceVersion moves on any change.
type platformObject struct {
	UID             types.UID
	ResourceVersion string
	Labels          map[string]string
	Annotations     map[string]string
	Data            map[string][]byte
	StringData      map[string]string
}

type serviceState struct {
	UID          types.UID
	ClusterIPs   []string
	Ports        []servicePort
	LoadBalancer corev1.LoadBalancerStatus
}

// servicePort is a port of the server's Service as its clients see it: its
// target port is the server's, which changes from v1's to v2's.
type servicePort struct {
	Name     string
	Protocol corev1.Protocol
	Port     int32
	NodePort int32
}

// capturePlatform reads the platformState.
func capturePlatform(ctx context.Context, t *testing.T) platformState {
	t.Helper()
	ns := framework.SystemNamespace
	out := platformState{Objects: make(map[string]platformObject)}
	for _, name := range names.V1Platform("Secret") {
		var s corev1.Secret
		err := cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s)
		if apierrors.IsNotFound(err) {
			continue
		}
		require.NoError(t, err)
		out.Objects["Secret "+name] = platformObject{
			UID: s.UID, ResourceVersion: s.ResourceVersion, Labels: s.Labels, Annotations: s.Annotations, Data: s.Data,
		}
	}
	for _, name := range names.V1Platform("ConfigMap") {
		var cm corev1.ConfigMap
		err := cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cm)
		if apierrors.IsNotFound(err) {
			continue
		}
		require.NoError(t, err)
		out.Objects["ConfigMap "+name] = platformObject{
			UID: cm.UID, ResourceVersion: cm.ResourceVersion, Labels: cm.Labels, Annotations: cm.Annotations, StringData: cm.Data, Data: cm.BinaryData,
		}
	}
	require.Contains(t, out.Objects, "Secret "+names.V1(names.Accounts))
	var svc corev1.Service
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: "everest"}, &svc))
	out.Service = serviceState{UID: svc.UID, ClusterIPs: svc.Spec.ClusterIPs, LoadBalancer: svc.Status.LoadBalancer}
	for _, p := range svc.Spec.Ports {
		out.Service.Ports = append(out.Service.Ports, servicePort{Name: p.Name, Protocol: p.Protocol, Port: p.Port, NodePort: p.NodePort})
	}
	return out
}

// checkInitialAdminPassword checks that admin's password, when v1 still
// kept the generated one in plain text, is in v2's initial admin password
// Secret, and that v2's accounts hold no plain text.
func checkInitialAdminPassword(ctx context.Context, t *testing.T, v1 platformState) {
	t.Helper()
	ns := framework.SystemNamespace
	s := &corev1.Secret{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: names.V2(names.Accounts)}, s))
	for k := range s.Annotations {
		assert.False(t, strings.HasPrefix(k, inventory.InsecurePasswordAnnotationPrefix), "v2's accounts mark no plain-text password: %s", k)
	}
	assert.NotContains(t, string(s.Data[common.EverestAccountsFileName]), framework.AdminPassword, "v2's accounts hold no plain text")
	if _, plain := v1.Objects["Secret "+names.V1(names.Accounts)].Annotations[inventory.InsecurePasswordAnnotationPrefix+"admin"]; !plain {
		return
	}
	initial := &corev1.Secret{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: names.V2(names.InitialAdminPassword)}, initial))
	assert.Equal(t, framework.AdminPassword, string(initial.Data[common.InitialAdminPasswordKey]), "admin finds its generated password")
}

// checkRehashed checks that, once each user logged in to v2, v2 stores
// every password hash with the current parameters.
func checkRehashed(ctx context.Context, t *testing.T) {
	t.Helper()
	s := &corev1.Secret{}
	require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: framework.SystemNamespace, Name: names.V2(names.Accounts)}, s))
	users := make(map[string]*v2accounts.Account)
	require.NoError(t, yamlv2.Unmarshal(s.Data[common.EverestAccountsFileName], users))
	want := fmt.Sprintf("$pbkdf2-sha256$i=%d$", password.Iterations)
	for _, a := range accounts() {
		require.Contains(t, users, a.Username)
		assert.True(t, strings.HasPrefix(users[a.Username].PasswordHash, want),
			"%s's hash is stored at %d iterations once it logged in", a.Username, password.Iterations,
		)
	}
}

// perconaCR is the spec of a database's Percona custom resource, and the
// field of it switch pins.
type perconaCR struct {
	db   *framework.Database
	pin  string
	spec map[string]any
}

// capturePerconaCRs reads the databases' Percona custom resources.
func capturePerconaCRs(ctx context.Context, t *testing.T) []perconaCR {
	t.Helper()
	engines := map[framework.Engine]inventory.Engine{
		framework.PXC: inventory.EnginePXC, framework.PSMDB: inventory.EnginePSMDB, framework.PostgreSQL: inventory.EnginePostgreSQL,
	}
	out := make([]perconaCR, 0, len(installation.Databases))
	for _, db := range installation.Databases {
		u, err := kube.Get(ctx, cluster.Client, db.UpstreamGVK(), db.Namespace, db.Name)
		require.NoError(t, err)
		spec, _, err := unstructured.NestedMap(u.Object, "spec")
		require.NoError(t, err)
		out = append(out, perconaCR{db: db, pin: ledger.InitImageField(engines[db.Engine]), spec: spec})
	}
	return out
}

// checkOnlyPinned checks that switch changed nothing of the specs of the
// Percona custom resources but the field it pins the init image with.
func checkOnlyPinned(ctx context.Context, t *testing.T, before []perconaCR) {
	t.Helper()
	for _, b := range before {
		u, err := kube.Get(ctx, cluster.Client, b.db.UpstreamGVK(), b.db.Namespace, b.db.Name)
		require.NoError(t, err)
		now, _, err := unstructured.NestedMap(u.Object, "spec")
		require.NoError(t, err)
		was := runtime.DeepCopyJSON(b.spec)
		if b.pin != "" {
			field := strings.Split(strings.TrimPrefix(b.pin, "/spec/"), "/")
			unstructured.RemoveNestedField(was, field...)
			unstructured.RemoveNestedField(now, field...)
		}
		assert.Equal(t, was, now, "%s: switch changes only %s of the spec", b.db.Key(), b.pin)
	}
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
	for _, name := range []string{names.V2(names.ServerDeployment), names.V2(names.OperatorDeployment)} {
		d := &appsv1.Deployment{}
		require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, d))
		assert.Positive(t, d.Status.AvailableReplicas, name)
	}
	checkCoreImages(ctx, t)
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

// checkCoreImages checks, when the run loaded the core's images
// (E2E_CORE_IMAGES), that v2's server and controller run them: the core
// built from the checkout, whose images no registry has, so that a
// Deployment available with them runs what the run loaded.
func checkCoreImages(ctx context.Context, t *testing.T) {
	t.Helper()
	if cfg.CoreImages == "" {
		return
	}
	want, err := framework.ArchiveImages(cfg.CoreImages)
	require.NoError(t, err)
	for _, name := range []string{names.V2(names.ServerDeployment), names.V2(names.OperatorDeployment)} {
		d := &appsv1.Deployment{}
		require.NoError(t, cluster.Client.Get(ctx, client.ObjectKey{Namespace: framework.SystemNamespace, Name: name}, d))
		for _, c := range d.Spec.Template.Spec.Containers {
			assert.Contains(t, want, c.Image, "%s, container %s, runs the core built from the checkout", name, c.Name)
			t.Logf("v2's %s, container %s, runs %s", name, c.Name, c.Image)
		}
		assert.Positive(t, d.Status.AvailableReplicas, name)
	}
}

var providerGVK = schema.GroupVersionKind{Group: "core.openeverest.io", Version: "v1", Kind: "Provider"} //nolint:gochecknoglobals // read-only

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
