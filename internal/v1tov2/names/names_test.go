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

package names_test

import (
	"bytes"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	chart "github.com/openeverest/openeverest/v2/charts/openeverest"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

//nolint:gochecknoglobals // a test flag
var update = flag.Bool("update", false, "update the golden files in testdata")

// TestV2NamesAreCores fails when a v2 name of the table isn't the one
// core uses: its constant, or the core chart's.
func TestV2NamesAreCores(t *testing.T) {
	t.Parallel()

	for id, want := range map[names.ID]string{
		names.Accounts:             common.EverestAccountsSecretName,
		names.InitialAdminPassword: common.InitialAdminPasswordSecretName,
		names.JWT:                  common.EverestJWTSecretName,
		names.Blocklist:            common.EverestBlocklistSecretName,
		names.RBAC:                 common.EverestRBACConfigMapName,
		names.Settings:             common.EverestSettingsConfigMapName,
		names.ServerDeployment:     common.PerconaEverestDeploymentName,
		names.DBNamespaceMarker:    common.ManagedNamespaceLabel + "=" + common.ManagedNamespaceValue,
	} {
		assert.Equal(t, want, names.V2(id), "%s", id)
	}

	// The chart names its Deployments where core has no constant.
	for _, id := range []names.ID{names.ServerDeployment, names.OperatorDeployment} {
		assert.Contains(t, chartDeployments(t), names.V2(id), "the core chart has no Deployment %s (%s)", names.V2(id), id)
	}
}

// TestV2ServerServiceIsTheCharts fails when the core chart's server
// Service isn't names.V2ServerService.
func TestV2ServerServiceIsTheCharts(t *testing.T) {
	t.Parallel()
	b, err := fs.ReadFile(chart.Chart, "values.yaml")
	require.NoError(t, err)
	var values struct {
		Server struct {
			Service struct {
				Name string `json:"name"`
			} `json:"service"`
		} `json:"server"`
	}
	require.NoError(t, yaml.Unmarshal(b, &values))
	assert.Equal(t, names.V2ServerService, values.Server.Service.Name)
}

// chartDeployments returns the names of the Deployments the core chart's
// templates render.
func chartDeployments(t *testing.T) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(chart.Chart, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".yaml" {
			return err
		}
		b, err := fs.ReadFile(chart.Chart, path)
		if err != nil {
			return err
		}
		for doc := range strings.SplitSeq(string(b), "\n---") {
			_, rest, ok := strings.Cut(doc, "kind: Deployment\nmetadata:\n  name: ")
			if !ok {
				continue
			}
			name, _, _ := strings.Cut(rest, "\n")
			out = append(out, strings.TrimSpace(name))
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, out)
	return out
}

// TestV1NamesAreTheTools fails when a v1 name of the table isn't the one
// the tool looks v1 up by.
func TestV1NamesAreTheTools(t *testing.T) {
	t.Parallel()

	assert.Equal(t, inventory.DBNamespaceLabel+"="+inventory.DBNamespaceLabelValue, names.V1(names.DBNamespaceMarker))
	assert.Equal(t, names.SystemNamespaceName, names.V1(names.SystemNamespace))
	for _, e := range inventory.Engines() {
		_, ok := names.ProviderName(string(e))
		assert.True(t, ok, "the table has no Provider for the engine %s", e)
	}
}

func TestTable(t *testing.T) {
	t.Parallel()

	seen := make(map[names.ID]bool)
	for _, r := range names.Table() {
		assert.False(t, seen[r.ID], "%s twice", r.ID)
		seen[r.ID] = true
		assert.NotEmpty(t, r.V1, r.ID)
		assert.NotEmpty(t, r.Reason, r.ID)
		assert.NotEqual(t, '.', r.Reason[len(r.Reason)-1], "%s: the renderers end the reason", r.ID)
		switch r.Fate {
		case names.Kept:
			assert.Equal(t, r.V1, r.V2, "%s: kept under its v1 name", r.ID)
			assert.Empty(t, r.V1Deleted, "%s: kept", r.ID)
		case names.Copied:
			assert.NotEqual(t, r.V1, r.V2, "%s: copied under its v2 name", r.ID)
			assert.Equal(t, names.AtFinalize, r.V1Deleted, "%s: v1's is left as it is until finalize", r.ID)
		case names.Converted, names.NotCarriedOver:
			assert.NotEmpty(t, r.V1Deleted, r.ID)
		default:
			t.Errorf("%s: fate %q", r.ID, r.Fate)
		}
	}
}

func TestPlatform(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"everest-accounts", "everest-jwt", "everest-blocklist"}, names.V1Platform("Secret"))
	assert.Equal(t, []string{"everest-rbac", "everest-settings"}, names.V1Platform("ConfigMap"))
	assert.Equal(t, []string{
		common.EverestAccountsSecretName, common.InitialAdminPasswordSecretName, common.EverestJWTSecretName, common.EverestBlocklistSecretName,
	}, names.V2Platform("Secret"))
	assert.Equal(t, []string{common.EverestRBACConfigMapName, common.EverestSettingsConfigMapName}, names.V2Platform("ConfigMap"))
}

func TestFor(t *testing.T) {
	t.Parallel()

	in := names.Installation{
		Namespace:     "everest-system",
		Release:       "everest-system",
		ServerService: "everest-api",
		Secrets:       []string{"everest-accounts", "everest-jwt"},
		ConfigMaps:    []string{"everest-rbac", "everest-settings"},
		DBNamespaces:  []string{"a-team", "everest"},
		Engines:       []string{"psmdb", "pxc"},
		Databases: []names.Database{
			{Namespace: "a-team", Name: "orders", Engine: "pxc"},
			{Namespace: "everest", Name: "mig-psmdb", Engine: "psmdb"},
			{Namespace: "everest", Name: "mig-pg", Engine: "postgresql"},
		},
		Kinds: []names.ID{names.DatabaseCluster, names.BackupStorage},
	}
	rows := names.For(in)
	got := make([]string, 0, len(rows))
	for _, r := range rows {
		assert.Empty(t, r.When, r.ID)
		got = append(got, r.Object()+" -> "+r.V2Object())
	}
	assert.Equal(t, []string{
		"Namespace everest-system -> Namespace everest-system",
		"Helm release everest-system/everest-system -> Helm release everest-system/everest-system",
		"Deployment everest-system/everest-server -> Deployment everest-system/openeverest-server",
		"Deployment everest-system/everest-operator -> Deployment everest-system/openeverest-controller",
		"Service everest-system/everest-api -> Service everest-system/everest-api",
		"Secret everest-system/everest-accounts -> Secret everest-system/openeverest-accounts",
		"Secret everest-system/everest-jwt -> Secret everest-system/openeverest-jwt",
		"ConfigMap everest-system/everest-rbac -> ConfigMap everest-system/openeverest-rbac",
		"ConfigMap everest-system/everest-settings -> ConfigMap everest-system/openeverest-settings",
		"Label app.kubernetes.io/managed-by=everest on Namespace a-team -> Label openeverest.io/managed-namespace=true on Namespace a-team",
		"Label app.kubernetes.io/managed-by=everest on Namespace everest -> Label openeverest.io/managed-namespace=true on Namespace everest",
		"Secret a-team/everest-secrets-orders -> Secret a-team/orders-credentials",
		"Secret everest/everest-secrets-mig-psmdb -> Secret everest/mig-psmdb-credentials",
		"Secret everest/everest-secrets-mig-pg -> Secret everest/mig-pg-pguser-postgres",
		"DatabaseEngine percona-xtradb-cluster -> Provider percona-xtradb-cluster",
		"DatabaseEngine percona-server-mongodb -> Provider percona-server-mongodb",
		"Kind DatabaseCluster.everest.percona.com -> Kind Instance.core.openeverest.io",
		"Kind BackupStorage.everest.percona.com -> Kind BackupStorage.backup.openeverest.io",
		"Kind DatabaseEngine.everest.percona.com -> Kind Provider.core.openeverest.io",
		"Kind PodSchedulingPolicy.everest.percona.com -> -",
		"Kind LoadBalancerConfig.everest.percona.com -> -",
		"Kind DataImporter.everest.percona.com -> -",
	}, got)

	t.Run("HTTPS and the initial admin password", func(t *testing.T) {
		t.Parallel()
		in := in
		in.ServerTLSSecret = "my-tls"
		in.InitialAdminPassword = true
		var got []string
		for _, r := range names.For(in) {
			if r.Kind == "Secret" && r.Namespace == "everest-system" {
				got = append(got, r.V1+" -> "+r.V2)
			}
		}
		assert.Equal(t, []string{
			"my-tls -> my-tls",
			"everest-accounts -> openeverest-accounts",
			"everest-accounts -> openeverest-initial-admin-password",
			"everest-jwt -> openeverest-jwt",
		}, got)
	})
}

// TestCredentialsSecret checks the names of the credentials Secrets are
// the table's.
func TestCredentialsSecret(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "everest-secrets-orders", names.V1CredentialsSecret("orders"))
	assert.Equal(t, "orders-credentials", names.CredentialsSecret("pxc", "orders"))
	assert.Equal(t, "orders-credentials", names.CredentialsSecret("psmdb", "orders"))
	assert.Equal(t, "orders-pguser-postgres", names.CredentialsSecret("postgresql", "orders"))
	assert.Empty(t, names.CredentialsSecret("mysql", "orders"), "an engine the table doesn't know")
	for _, id := range []names.ID{names.Credentials, names.PGCredentials} {
		r := names.Get(id)
		assert.Equal(t, names.Copied, r.Fate, id)
		assert.Equal(t, names.AtAdopt, r.At, id)
		assert.Equal(t, names.V1CredentialsSecret("<database>"), r.V1, id)
	}
	assert.Equal(t, names.CredentialsSecret("pxc", "<database>"), names.V2(names.Credentials))
	assert.Equal(t, names.CredentialsSecret("postgresql", "<database>"), names.V2(names.PGCredentials))
}

// TestMarkdown renders the table for the documentation, into the golden
// file testdata/table.md: go test -update writes it.
func TestMarkdown(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	require.NoError(t, names.WriteMarkdown(&b, names.Table()))
	golden(t, "table.md", b.Bytes())
}

func TestWriteText(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	require.NoError(t, names.WriteText(&b, names.For(names.Installation{Secrets: []string{"everest-accounts"}})))
	golden(t, "for.txt", b.Bytes())
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}
	want, err := os.ReadFile(path) //nolint:gosec // the test's own file.
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}
