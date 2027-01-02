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
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// The objects a phase may change, for framework.AssertUnchanged.

// inUseParts are the parts of an object core changes when an Instance
// refers to it: the count of its referrers, an annotation, and the in-use
// protection finalizer.
//
//nolint:gochecknoglobals // a constant list.
var inUseParts = []string{framework.PartAnnotations, framework.PartFinalizers}

// toolState allows the tool's own objects in the system namespace: its
// progress record, the export of v1, the ledger and adopt's snapshots.
func toolState() framework.Allow {
	return framework.Allow{
		Namespace: framework.SystemNamespace, Name: "openeverest-v1-to-v2*",
		Why: "the tool's own state: its progress record, the export of v1, the ledger and adopt's snapshots",
	}
}

// adoptAllowed allows what adopting d changes: the objects of d, which
// are named after it in its namespace (its Instance, its Percona custom
// resource and what the operator and the provider make for it, its users
// Secret, its post-adoption backup), the Backups its v1 backups are
// converted to, and core's count of the Instance's references. Nothing of
// another database.
func adoptAllowed(d *framework.Database) []framework.Allow {
	allow := []framework.Allow{toolState()}
	for _, name := range []string{d.Name, d.Name + "-*", "*-" + d.Name, "*-" + d.Name + "-*"} {
		allow = append(allow, framework.Allow{
			Namespace: d.Namespace, Name: name,
			Why: "an object of the database adopted, named after it",
		})
	}
	if d.Engine == framework.PXC && d.PITR {
		allow = append(allow, framework.Allow{
			Group: "networking.k8s.io", Kind: "IPAddress", Changes: []framework.Change{framework.Created, framework.Deleted},
			Why: "the cluster IP of the binlog collector's Service, <name>-pitr, which the operator deletes as the handover turns PITR off, " +
				"and makes again once the provider turns it on",
		})
	}
	return append(allow,
		framework.Allow{
			Group: backupGVK.Group, Kind: backupGVK.Kind, Namespace: d.Namespace, Changes: []framework.Change{framework.Created},
			Why: "the Backups adopt converts the database's v1 backups to, named as they are",
		},
		framework.Allow{
			Group: "*.openeverest.io", Parts: inUseParts,
			Why: "core counts the Instance's references to its storages, classes and destinations",
		},
		framework.Allow{
			Kind: "Secret", Namespace: d.Namespace, Parts: inUseParts,
			Why: "core counts the Instance's references to credentials Secrets",
		},
	)
}

// finalizeAllowed allows what finalize changes: it deletes v1's objects,
// orphaning what they own, its CRDs, with the APIServices the API server
// made for their groups, what v1's operators left behind, and the tool's
// state. With olmRoles, the ClusterRoles OLM created, it also allows the
// removal of OLM's CRDs and of those ClusterRoles, and the aggregated
// ClusterRoles losing their rules. Nothing else: no object v1 owned is
// garbage-collected.
func finalizeAllowed(olmRoles *olmRoles, unadopted ...*framework.Database) []framework.Allow {
	deleted := []framework.Change{framework.Deleted}
	allow := []framework.Allow{
		toolState(),
		{Group: "*everest.percona.com", Changes: deleted, Why: "v1's objects"},
		{Group: crdGVK.Group, Kind: crdGVK.Kind, Name: "*.everest.percona.com", Changes: deleted, Why: "v1's CRDs"},
		{Group: "apiregistration.k8s.io", Kind: "APIService", Name: "*.everest.percona.com", Changes: deleted, Why: "the APIServices of v1's CRDs"},
		{Parts: []string{framework.PartOwnerReferences}, Why: "deleting v1's objects with orphan propagation drops them from their dependents' owner references"},
		{Kind: "Secret", Name: "pxc-webhook-ssl", Changes: deleted, Why: "the PXC operator's webhook certificate, which v1's operator left"},
		{
			Kind: "Namespace", Name: framework.SystemNamespace, Parts: []string{framework.PartAnnotations},
			Why: "finalize removes the switched annotation from the system namespace",
		},
	}
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range names.V1Platform(kind) {
			allow = append(allow, framework.Allow{
				Kind: kind, Namespace: framework.SystemNamespace, Name: name, Changes: deleted,
				Why: "v1's platform objects, which finalize removes",
			})
		}
	}
	for _, ns := range installation.V1.DBNamespaces() {
		allow = append(allow, framework.Allow{
			Kind: "Namespace", Name: ns, Parts: []string{framework.PartLabels},
			Why: "finalize removes v1's marker label from the DB namespaces",
		})
	}
	// finalize deletes v1's users Secret of a database whose cluster
	// reads v2's; checkV1CredentialsGone checks which. A database left
	// unadopted keeps it.
	for _, d := range installation.Databases {
		if slices.Contains(unadopted, d) {
			continue
		}
		allow = append(allow, framework.Allow{
			Kind: "Secret", Namespace: d.Namespace, Name: names.V1CredentialsSecret(d.Name), Changes: deleted,
			Why: "v1's users Secret of " + d.Key() + ", once its cluster reads v2's",
		})
	}
	if olmRoles == nil {
		return allow
	}
	allow = append(allow,
		framework.Allow{Group: "operators.coreos.com", Changes: deleted, Why: "OLM's objects, deleted with its CRDs"},
		framework.Allow{Group: crdGVK.Group, Kind: crdGVK.Kind, Name: "*.operators.coreos.com", Changes: deleted, Why: "OLM's CRDs"},
		framework.Allow{Group: "apiregistration.k8s.io", Kind: "APIService", Name: "*.operators.coreos.com", Changes: deleted, Why: "the APIServices of OLM's CRDs"},
		framework.Allow{
			Group: crdGVK.Group, Kind: crdGVK.Kind, Name: "*.percona.com", Parts: []string{framework.PartLabels},
			Why: "the operators' CRDs lose OLM's operators.coreos.com/<package>.<namespace> labels",
		},
	)
	for _, name := range olmRoles.created {
		allow = append(allow, framework.Allow{
			Group: rbacv1.GroupName, Kind: "ClusterRole", Name: name, Changes: deleted,
			Why: "a ClusterRole OLM created (" + ledger.OLMManagedLabel + ")",
		})
	}
	for _, name := range olmRoles.aggregated {
		allow = append(allow, framework.Allow{
			Group: rbacv1.GroupName, Kind: "ClusterRole", Name: name, Parts: []string{framework.PartSpec},
			Why: "an aggregated ClusterRole, which loses the rules of OLM's ClusterRoles",
		})
	}
	return allow
}

// olmRoles are the ClusterRoles of the cluster that removing OLM changes.
type olmRoles struct {
	// created are those OLM created.
	created []string
	// aggregated are those that aggregate others, such as admin.
	aggregated []string
}

// olmClusterRoles lists the ClusterRoles removing OLM changes.
func olmClusterRoles(ctx context.Context, t *testing.T) *olmRoles {
	t.Helper()
	var roles rbacv1.ClusterRoleList
	require.NoError(t, cluster.Client.List(ctx, &roles))
	r := &olmRoles{}
	for _, cr := range roles.Items {
		if cr.Labels[ledger.OLMManagedLabel] == "true" {
			r.created = append(r.created, cr.Name)
		}
		if cr.AggregationRule != nil {
			r.aggregated = append(r.aggregated, cr.Name)
		}
	}
	return r
}

// checkOLMGone checks no CRD of OLM and no ClusterRole OLM created
// remain.
func checkOLMGone(ctx context.Context, t *testing.T) {
	t.Helper()
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(crdGVK.GroupVersion().WithKind(crdGVK.Kind + "List"))
	require.NoError(t, cluster.Client.List(ctx, l))
	for _, crd := range l.Items {
		g, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
		assert.NotEqual(t, "operators.coreos.com", g, "OLM's CRD %s remains", crd.GetName())
	}
	var roles rbacv1.ClusterRoleList
	require.NoError(t, cluster.Client.List(ctx, &roles, client.MatchingLabels{ledger.OLMManagedLabel: "true"}))
	for _, r := range roles.Items {
		assert.Fail(t, "a ClusterRole OLM created remains", "ClusterRole %s", r.Name)
	}
}

// checkPinGone checks the init image switch pins on the custom resource
// cr of d is gone, as adopt leaves it: the provider renders none.
func checkPinGone(t *testing.T, d *framework.Database, cr *unstructured.Unstructured) {
	t.Helper()
	var path []string
	switch d.Engine {
	case framework.PSMDB:
		path = []string{"spec", "initImage"}
	case framework.PXC:
		path = []string{"spec", "initContainer", "image"}
	case framework.PostgreSQL:
		return
	}
	v, found, _ := unstructured.NestedFieldNoCopy(cr.Object, path...)
	assert.False(t, found, "%s: the init image switch pinned remains, .%s is %v", d.Key(), strings.Join(path, "."), v)
}

// checkPGSchema checks the user of the PostgreSQL database d has no
// schema of its own in the postgres database, where v1 had none, and that
// a table it creates without a schema goes to public, as it did under v1.
func checkPGSchema(ctx context.Context, d *framework.Database) error {
	creds, err := (&framework.Workload{Cluster: cluster}).Credentials(ctx, d)
	if err != nil {
		return err
	}
	psql := func(stmt string) (string, error) { return pgQuery(ctx, d, creds, stmt) }
	var problems []string
	n, err := psql("SELECT count(*) FROM pg_namespace WHERE nspname = current_user")
	if err != nil {
		return err
	}
	if n != "0" {
		problems = append(problems, fmt.Sprintf("the user %s has a schema of its own in the database postgres", creds["user"]))
	}
	if _, err := psql("CREATE TABLE IF NOT EXISTS e2e_schema_probe (id int)"); err != nil {
		return err
	}
	schema, err := psql("SELECT relnamespace::regnamespace FROM pg_class WHERE oid = 'e2e_schema_probe'::regclass")
	if err != nil {
		return err
	}
	if _, err := psql("DROP TABLE e2e_schema_probe"); err != nil {
		return err
	}
	if schema != "public" {
		problems = append(problems, fmt.Sprintf("a table created without a schema goes to %s, not public", schema))
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// pgQuery runs stmt in the postgres database of d as the user of creds,
// in the client pod and container framework.Workload runs its queries in.
func pgQuery(ctx context.Context, d *framework.Database, creds map[string][]byte, stmt string) (string, error) {
	out, err := cluster.Exec(ctx, d.Namespace, "e2e-client-"+string(d.Engine), "client",
		"env", "PGPASSWORD="+string(creds["password"]), "PGCONNECT_TIMEOUT=5",
		"psql", "-h", framework.Endpoint(d), "-U", string(creds["user"]), "-d", "postgres",
		"-v", "ON_ERROR_STOP=1", "-tAc", stmt,
	)
	if err != nil {
		return "", fmt.Errorf("%s: %w", stmt, err)
	}
	return strings.TrimSpace(out), nil
}
