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

package ledger

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func survey(t *testing.T, objs ...client.Object) *Survey {
	t.Helper()
	ctx := t.Context()
	c := v1test.NewClient(t, nil, objs...)
	inv, err := inventory.Discover(ctx, c, v1test.SystemNamespace, v1test.ReleaseName)
	require.NoError(t, err)
	rels, err := helmx.DiscoverV1Releases(ctx, c, v1test.SystemNamespace, v1test.ReleaseName, inv.DBNamespaces)
	require.NoError(t, err)
	s, err := Build(ctx, c, Input{SystemNamespace: v1test.SystemNamespace, Releases: rels, Inventory: inv})
	require.NoError(t, err)
	return s
}

func refNames(refs []kube.ObjRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.Kind + " " + r.Key()
	}
	return out
}

func TestBuild(t *testing.T) {
	t.Parallel()
	s := survey(t, v1test.Rendered(t)...)
	l := s.Ledger

	assert.NotEmpty(t, l.SystemNamespaceUID)
	require.Len(t, l.V1Releases, 1)
	r := l.V1Releases[0]
	assert.Equal(t, v1test.ReleaseName, r.Name)
	assert.Len(t, r.Records, 2, "both revisions' Secrets")
	for _, o := range r.Objects {
		assert.NotEmpty(t, o.UID, "%s is recorded by UID", o.Key())
	}
	want := []string{
		"Namespace everest-system", "Namespace everest-monitoring", "CustomResourceDefinition databaseclusters.everest.percona.com",
		"Deployment everest-system/everest-operator", "Deployment everest-system/everest-server",
		"Service everest-system/everest-operator-webhook-service",
		"ValidatingWebhookConfiguration everest-operator-validating-webhook-configuration",
		"Secret everest-system/everest-jwt", "ConfigMap everest-system/everest-settings",
	}
	assert.Equal(t, want, refNames(r.Objects),
		"the live objects of the manifest, namespaced in the release's namespace by default; everest-gone is gone",
	)

	assert.Equal(t, []string{"Namespace everest-monitoring"}, refNames(s.Namespaces))
	assert.ElementsMatch(t, []string{"Namespace everest", "Namespace everest-system"}, refNames(s.KeptNamespaces))
	assert.Len(t, l.Workloads, 2)
	for _, w := range l.Workloads {
		assert.Equal(t, int32(1), w.Replicas)
	}
	assert.Equal(t, []string{"ValidatingWebhookConfiguration everest-operator-validating-webhook-configuration"}, refNames(l.Webhooks))
	assert.Equal(t, []string{"CustomResourceDefinition databaseclusters.everest.percona.com"}, refNames(s.CRDs))
	assert.False(t, s.OLMInstalledByV1)

	kinds := make(map[string]int)
	for _, o := range l.V1Objects {
		kinds[o.Kind]++
	}
	wantKinds := map[string]int{
		"DatabaseCluster": 3, "BackupStorage": 1, "MonitoringConfig": 1, "DatabaseClusterBackup": 1,
		"DatabaseClusterRestore": 1, "DataImportJob": 1,
	}
	assert.Equal(t, wantKinds, kinds)
	assert.Equal(t, []string{"BackupStorage everest/mig-s3"}, refNames(s.InUse), "finalize strips in-use-protection")
	finalized := make([]string, 0, len(s.Finalized))
	for _, f := range s.Finalized {
		finalized = append(finalized, f.Object.Kind+" "+f.Object.Key())
	}
	assert.Contains(t, finalized, "DatabaseCluster everest/mig-pxc")
	assert.Contains(t, finalized, "DatabaseClusterBackup everest/mig-pxc-backup")
	assert.Len(t, l.PerconaCRs, 3)
}

func TestActions(t *testing.T) {
	t.Parallel()
	s := survey(t, v1test.Rendered(t)...)
	plan := &planfile.Plan{}
	for _, cr := range s.Ledger.PerconaCRs {
		if field := InitImageField(inventory.Engine(cr.Engine)); field != "" {
			plan.Databases = append(plan.Databases, planfile.DatabasePlan{
				Namespace: cr.Namespace, Name: cr.Name, Engine: cr.Engine, InitImagePin: &planfile.PinPlan{Field: field, Image: "init:1"},
			})
		}
	}
	core := planfile.ChartLock{Release: "core", Version: "2.0.0", File: "charts/openeverest-2.0.0.tgz"}
	extensions := []planfile.ChartLock{
		{Extension: "pmm", Release: "monitoring-pmm", Chart: "monitoring-pmm", Version: "0.1.0"},
		{Extension: "postgresql", Release: "provider-percona-postgresql", Chart: "provider-percona-postgresql", Version: "0.8.0"},
		{Extension: "pxc", Release: "provider-percona-xtradb-cluster", Chart: "provider-percona-xtradb-cluster", Version: "0.6.0"},
	}
	actions := Actions(ActionsInput{
		Survey: s, Plan: plan, Core: &core, Extensions: extensions, SystemNamespace: v1test.SystemNamespace,
		DBNamespaces: []string{v1test.DBNamespace},
	})

	by := func(name string) planfile.Action {
		t.Helper()
		for _, a := range actions {
			if a.Object.Kind+" "+a.Object.Key() == name {
				return a
			}
		}
		require.Failf(t, "no action", "on %s", name)
		return planfile.Action{}
	}
	steps := func(a planfile.Action) string { return a.Phase + "/" + a.Step + " " + string(a.Verb) }
	all := func(name string) string {
		var out []string
		for _, a := range actions {
			if a.Object.Kind+" "+a.Object.Key() == name {
				out = append(out, steps(a))
			}
		}
		return strings.Join(out, ", ")
	}

	assert.Equal(t, "switch/freeze-v1 delete", steps(by("ValidatingWebhookConfiguration everest-operator-validating-webhook-configuration")))
	assert.Equal(t, "switch/freeze-v1 scale", steps(by("Deployment everest-system/everest-operator")))
	assert.Equal(t, "switch/remove-v1-release keep", steps(by("CustomResourceDefinition databaseclusters.everest.percona.com")),
		"the CRD survives switch",
	)
	assert.Equal(t, "switch/remove-v1-release patch", steps(by("Namespace everest-system")), "the system namespace is kept")
	assert.Equal(t, "switch/remove-v1-release delete", steps(by("Namespace everest-monitoring")))
	assert.Equal(t, "switch/remove-v1-release keep", steps(by("Secret everest-system/everest-jwt")), "v1's platform Secret is left as it is")
	assert.Equal(t, "switch/create-platform create", steps(by("Secret everest-system/openeverest-accounts")), "v2's accounts are created from v1's")
	assert.Equal(t, "switch/create-platform create", steps(by("ConfigMap everest-system/openeverest-rbac")))
	assert.Equal(t, "switch/remove-v1-release patch, switch/create-platform patch, finalize/remove-v1-platform patch", all("Namespace everest-system"),
		"the system namespace is kept, marked as switched, and unmarked at finalize",
	)
	assert.Equal(t, "switch/remove-v1-release keep, finalize/remove-v1-platform delete", all("Secret everest-system/everest-jwt"),
		"v1's platform Secret is left as it is until finalize",
	)
	assert.Equal(t, "switch/install-core install", steps(by("Release everest-system/core")))
	assert.Equal(t, "finalize/remove-v1-credentials delete", all("Secret everest/everest-secrets-mig-pxc"),
		"v1's credentials of a database are deleted at finalize, once its cluster reads v2's",
	)
	for _, a := range actions {
		if a.Phase == state.PhaseSwitch {
			assert.NotEqual(t, "Secret everest-system/everest-blocklist", a.Object.Kind+" "+a.Object.Key(),
				"switch leaves v1's revoked sessions, which its release doesn't render, alone",
			)
		}
		assert.NotEqual(t, "Secret everest-system/openeverest-jwt", a.Object.Kind+" "+a.Object.Key(), "v2 makes its own JWT key")
	}
	for _, a := range actions {
		if a.Step == StepRemoveV1Release {
			assert.NotEqual(t, V1Group, groupOf(a.Object), "v1's objects are left to finalize: %s", a.Object)
		}
	}
	var installs, crds []string
	for _, a := range actions {
		switch a.Step {
		case StepInstallProviders:
			installs = append(installs, a.Object.Name)
		case StepApplyCRDs:
			crds = append(crds, a.Object.Name)
		}
	}
	assert.Equal(t, []string{"provider-percona-xtradb-cluster", "provider-percona-postgresql", "monitoring-pmm"}, installs,
		"the providers first, in engine order",
	)
	assert.Equal(t, []string{"provider-percona-xtradb-cluster 0.6.0", "provider-percona-postgresql 0.8.0"}, crds,
		"the operator CRDs of each provider",
	)
	assert.Equal(t, "switch/remove-v1-release delete", steps(by("Secret everest-system/sh.helm.release.v1.everest.v1")))
	assert.Equal(t, "switch/detach strip", steps(by("DatabaseCluster everest/mig-pxc")), "first acted on at detach")
	assert.Equal(t, "finalize/strip-finalizers strip, finalize/delete-v1-objects delete", all("BackupStorage everest/mig-s3"),
		"an object is listed at each step that acts on it, deleted last",
	)
	assert.Equal(t, "switch/freeze-v1 scale, switch/remove-v1-release delete", all("Deployment everest-system/everest-operator"))
	assert.Equal(t, "finalize/cleanup delete", all("Secret everest-system/openeverest-v1-to-v2-export-*"))

	seen := make(map[string]bool)
	last := -1
	order := append(SwitchSteps(), FinalizeSteps()...)
	for _, a := range actions {
		key := a.Step + "/" + a.Object.Kind + "/" + a.Object.Key()
		assert.False(t, seen[key], "%s is listed once per step", key)
		seen[key] = true
		i := indexOf(order, a.Step)
		require.GreaterOrEqual(t, i, 0, "step %s", a.Step)
		assert.GreaterOrEqual(t, i, last, "actions are in the order of the steps")
		last = i
	}

	pins := 0
	for _, a := range actions {
		if a.Step == StepPinInitImages {
			pins++
		}
	}
	assert.Equal(t, 2, pins, "the PXC and PSMDB custom resources")
}

func groupOf(r kube.ObjRef) string {
	group, _, ok := strings.Cut(r.APIVersion, "/")
	if !ok {
		return ""
	}
	return group
}

func TestActionsAtSwitch(t *testing.T) {
	t.Parallel()
	s := survey(t, v1test.Rendered(t)...)
	actions := Actions(ActionsInput{Ledger: s.Ledger, SystemNamespace: v1test.SystemNamespace})

	var rules []string
	for _, a := range actions {
		if a.Object.Name == "*" || a.Object.Kind == "*" {
			rules = append(rules, a.Step+" "+a.Object.Kind)
		}
		assert.NotEqual(t, state.PhaseFinalize+"/"+StepDeleteV1CRDs, a.Phase+"/"+a.Step, "the CRDs are read at finalize")
	}
	assert.Contains(t, rules, StepOwnerAudit+" *", "without the survey, owner-audit is listed by its rule")
	assert.Contains(t, rules, StepDetach+" PerconaXtraDBClusterBackup")
	detached := 0
	for _, a := range actions {
		if a.Step == StepDetach && groupOf(a.Object) == V1Group {
			detached++
		}
	}
	assert.Len(t, s.Ledger.V1Objects, detached, "every v1 object is detached")
}

func TestSwitchSteps(t *testing.T) {
	t.Parallel()
	steps := SwitchSteps()
	assert.Len(t, steps, 14)
	assert.Equal(t, indexOf(steps, StepInstallCore)-1, indexOf(steps, StepCheckOverlap), "check-overlap runs right before the first install")
}

func TestInstallOrder(t *testing.T) {
	t.Parallel()
	got := InstallOrder([]planfile.ChartLock{{Extension: "pmm"}, {Extension: "postgresql"}, {Extension: "psmdb"}, {Extension: "pxc"}})
	exts := make([]string, len(got))
	for i, c := range got {
		exts[i] = c.Extension
	}
	assert.Equal(t, []string{"pxc", "psmdb", "postgresql", "pmm"}, exts)
}

func indexOf(steps []string, step string) int {
	for i, s := range steps {
		if s == step {
			return i
		}
	}
	return -1
}

func TestServerTLSSecret(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, v1test.Rendered(t)...)
	rels, err := helmx.DiscoverV1Releases(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName, nil)
	require.NoError(t, err)
	name, err := ServerTLSSecret(t.Context(), c, rels)
	require.NoError(t, err)
	assert.Empty(t, name, "v1's server serves plain HTTP by default")

	name, err = ServerTLSSecret(t.Context(), c, nil)
	require.NoError(t, err)
	assert.Empty(t, name)
}

// TestBuildRecordsCSVPhases: the ledger records the phase of each CSV of a
// DB namespace, so that rollback knows which ones v1 ran.
func TestBuildRecordsCSVPhases(t *testing.T) {
	t.Parallel()
	objs := v1test.Rendered(t)
	phases := map[string]string{
		"percona-postgresql-operator.v3.1.0":      "Succeeded",
		"percona-xtradb-cluster-operator.v1.20.0": "Failed",
		"percona-server-mongodb-operator.v1.23.1": "",
	}
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GroupVersionKind() == ClusterServiceVersionGVK {
			require.Contains(t, phases, u.GetName())
			u.Object["status"] = map[string]any{"phase": phases[u.GetName()]}
		}
	}
	l := survey(t, objs...).Ledger
	require.Len(t, l.OLM, 1)
	assert.Equal(t, "everest", l.OLM[0].Namespace)
	assert.Equal(t, phases, l.OLM[0].CSVPhases)
}

func TestOperatorLeftovers(t *testing.T) {
	t.Parallel()
	ns := v1test.DBNamespace
	operator := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Namespace: ns, Name: pxcOperatorDeployment, UID: "pxc-operator", Labels: map[string]string{olmOwnerLabel: "percona-xtradb-cluster-operator.v1.20.0"},
	}}
	lease := func(name, holder string) *coordinationv1.Lease {
		return &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("lease-" + name)},
			Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
		}
	}
	webhookCert := v1test.NewSecret(ns, pxcWebhookSecret, "tls.crt")
	webhookCert.UID = "pxc-webhook-ssl"
	objs := append(v1test.Rendered(t),
		operator,
		lease("08db0feb.percona.com", "percona-xtradb-cluster-operator-6d4f8b9c7-x2kqz_0b7c6e1e-2f43-4a7e-9a35-6b1f1e1c2d3e"),
		lease("my-app.example.com", "my-app-5b9d7c6f4-abcde_c1d2"),
		webhookCert,
	)
	s := survey(t, objs...)
	var leftovers []kube.ObjRef
	for _, rec := range s.Ledger.OLM {
		leftovers = append(leftovers, rec.Leftovers...)
	}
	assert.Equal(t, []string{"Lease everest/08db0feb.percona.com", "Secret everest/pxc-webhook-ssl"}, refNames(leftovers),
		"the Lease the operator's pod holds and its webhook certificate, not another application's Lease",
	)
	for _, r := range leftovers {
		assert.NotEmpty(t, r.UID, "%s is recorded by UID", r.Key())
	}

	s.OLMInstalledByV1 = true
	actions := Actions(ActionsInput{Survey: s, SystemNamespace: v1test.SystemNamespace, DBNamespaces: []string{ns}})
	got := make(map[string]string)
	for _, a := range actions {
		if a.Phase == state.PhaseFinalize {
			got[a.Object.Kind+" "+a.Object.Key()] = a.Step + " " + string(a.Verb)
		}
	}
	assert.Equal(t, StepDeleteV1Leftovers+" delete", got["Lease everest/08db0feb.percona.com"])
	assert.Equal(t, StepDeleteV1Leftovers+" delete", got["Secret everest/pxc-webhook-ssl"])
	assert.Equal(t, StepRemoveOLMCRDs+" delete", got["ClusterRole *"], "OLM's ClusterRoles, by their rule")
	assert.Equal(t, StepRemoveOLMCRDs+" delete", got["CustomResourceDefinition *.operators.coreos.com"])
}

func TestOperatorLeftoversWithoutOLM(t *testing.T) {
	t.Parallel()
	holder := "percona-xtradb-cluster-operator-6d4f8b9c7-x2kqz_0b7c"
	webhookCert := v1test.NewSecret(v1test.DBNamespace, pxcWebhookSecret, "tls.crt")
	objs := append(v1test.Rendered(t),
		&coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Namespace: v1test.DBNamespace, Name: "08db0feb.percona.com"},
			Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
		},
		webhookCert,
	)
	s := survey(t, objs...)
	for _, rec := range s.Ledger.OLM {
		assert.Empty(t, rec.Leftovers, "without an operator OLM ran in %s, nothing there is v1's operator's", rec.Namespace)
	}
}

func TestOLMOperators(t *testing.T) {
	t.Parallel()
	ns := v1test.DBNamespace
	sub := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"name": "percona-xtradb-cluster-operator"}}}
	sub.SetGroupVersionKind(SubscriptionGVK)
	sub.SetNamespace(ns)
	sub.SetName("percona-xtradb-cluster-operator")
	operator := func(name string) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"spec": make(map[string]any)}}
		u.SetGroupVersionKind(OperatorGVK)
		u.SetName(name)
		u.SetUID(types.UID("op-" + name))
		return u
	}
	objs := append(v1test.Rendered(t), sub,
		operator("percona-xtradb-cluster-operator."+ns),
		// Another OLM's, for a namespace v1 doesn't use.
		operator("my-operator.elsewhere"),
	)
	s := survey(t, objs...)
	var ops []kube.ObjRef
	for _, rec := range s.Ledger.OLM {
		ops = append(ops, rec.Operators...)
	}
	require.Len(t, ops, 1)
	assert.Equal(t, "percona-xtradb-cluster-operator."+ns, ops[0].Name)
	assert.Equal(t, types.UID("op-percona-xtradb-cluster-operator."+ns), ops[0].UID)

	s.OLMInstalledByV1 = true
	actions := Actions(ActionsInput{Survey: s, SystemNamespace: v1test.SystemNamespace, DBNamespaces: []string{ns}})
	listed := slices.ContainsFunc(actions, func(a planfile.Action) bool {
		return a.Step == StepRemoveOLMCRDs && a.Object.Kind == "Operator" && a.Object.Name == ops[0].Name
	})
	assert.True(t, listed, "the plan lists the Operator's deletion")
}
