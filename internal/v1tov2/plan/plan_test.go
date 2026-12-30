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

package plan

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	helmrelease "helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/monitoring"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// monitored returns the installation of the fixtures with its PXC
// database monitored by the MonitoringConfig mig-pmm, whose Secret holds a
// PMM 3 token.
func monitored(t *testing.T) []client.Object {
	t.Helper()
	objs := installation(t)
	for _, o := range objs {
		u, ok := o.(*unstructured.Unstructured)
		if ok && u.GetKind() == "DatabaseCluster" && u.GetName() == "mig-pxc" {
			require.NoError(t, unstructured.SetNestedField(u.Object, "mig-pmm", "spec", "monitoring", "monitoringConfigName"))
		}
	}
	return append(objs, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: v1test.DBNamespace, Name: "mig-pmm"},
		Data:       map[string][]byte{"apiKey": []byte("glsa_token")},
	})
}

func TestBuild(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)
	in := testInput(t, c, false)

	res, err := Build(t.Context(), c, in)
	require.NoError(t, err)

	p := res.Plan
	require.Len(t, p.Instances, 3)
	assert.Len(t, p.Databases, 3)
	for _, u := range p.Instances {
		assert.Equal(t, "Instance", u.GetKind())
		assert.Empty(t, u.GetUID(), "GitOps-ready: no uid")
		assert.Empty(t, u.GetResourceVersion())
		_, hasStatus := u.Object["status"]
		assert.False(t, hasStatus)
	}
	require.Len(t, p.BackupStorages, 1, "the S3 BackupStorage")
	assert.Empty(t, p.MonitoringDestinations, "no database is monitored")
	assert.NotEmpty(t, p.Actions)

	l := res.Lock
	assert.Equal(t, v1test.Version, l.V1.Version)
	assert.Equal(t, []string{v1test.DBNamespace}, l.V1.DBNamespaces)
	assert.Equal(t, "2.0.0-alpha.2", l.Core.Version)
	assert.Equal(t, v1test.SystemNamespace, l.Core.Release)
	providers := make([]string, 0, len(l.Extensions))
	for _, e := range l.Extensions {
		providers = append(providers, e.Extension+"="+e.ProviderName)
		assert.NotEmpty(t, e.ArchiveSHA256)
		require.NoError(t, planfile.VerifyChart(in.Workdir, e), "the chart is kept in the work directory")
	}
	want := []string{"pxc=percona-xtradb-cluster", "psmdb=percona-server-mongodb", "postgresql=percona-postgresql"}
	assert.Equal(t, want, providers, "in install order, with the names of the Providers they install")
	require.NoError(t, planfile.VerifyChart(in.Workdir, l.Core))
	require.Len(t, l.V1.Releases, 1, "the main release; the fixtures have no DB namespace release")

	for _, d := range p.Databases {
		require.NotNil(t, d.Backup, d.Key())
		assert.Equal(t, []string{"mig-s3"}, d.Backup.Converts,
			"%s: adopt converts the backups in the namespace's only storage, which prepare takes a backup to", d.Key(),
		)
		users := names.CredentialsSecret(d.Engine, d.Name)
		if d.Engine == string(inventory.EnginePostgreSQL) {
			assert.Empty(t, d.SecretCopies, "%s: the operator carries the postgres user's password over to %s itself", d.Key(), users)
		} else {
			require.Len(t, d.SecretCopies, 1, d.Key())
			assert.Equal(t, names.V1CredentialsSecret(d.Name), d.SecretCopies[0].Source, "%s: v1's users Secret", d.Key())
			assert.Equal(t, users, d.SecretCopies[0].Target, "%s: copied to the provider's name", d.Key())
		}
		for _, path := range d.StripPaths {
			assert.NotContains(t, path, "/spec/pmm", "adopt turns v1's PMM off itself")
		}
	}

	installs := make(map[string]int)
	for _, a := range p.Actions {
		if a.Verb == planfile.VerbInstall {
			installs[a.Step]++
		}
	}
	assert.Equal(t, map[string]int{"apply-crds": 3, "install-core": 1, "install-providers": 3}, installs,
		"the CRDs of three providers, core and three providers",
	)
}

// TestBuildDroppedValues plans an installation whose v1 release was
// installed with values of the operator, the proxy and the server: plan
// notes the first two as dropped, as switch prints them, and not the
// server's, which switch carries over.
func TestBuildDroppedValues(t *testing.T) {
	t.Parallel()
	rel := v1test.NewHelmRelease(v1test.ReleaseName, 2, helmrelease.StatusDeployed, v1test.Version)
	rel.Config = map[string]any{
		"operator": map[string]any{
			"resources": map[string]any{"limits": map[string]any{"cpu": "1"}},
			"affinity":  map[string]any{"nodeAffinity": map[string]any{"x": "y"}},
		},
		"proxy":     map[string]any{"httpProxy": "http://proxy:3128"},
		"server":    map[string]any{"resources": map[string]any{"limits": map[string]any{"cpu": "1"}}},
		"telemetry": false,
	}
	objs := slices.DeleteFunc(installation(t), func(o client.Object) bool {
		_, ok := o.(*corev1.Secret)
		return ok && strings.HasPrefix(o.GetName(), "sh.helm.release.v1.")
	})
	objs = append(objs, v1test.ReleaseSecrets(t, rel)...)
	c := v1test.NewClient(t, nil, objs...)

	res, err := Build(t.Context(), c, testInput(t, c, false))
	require.NoError(t, err)
	got := make(map[string]string)
	for _, n := range res.Summary.Notes {
		if strings.HasPrefix(n.Object, "Helm release ") {
			assert.Equal(t, "Helm release "+v1test.SystemNamespace+"/"+v1test.ReleaseName, n.Object)
			got[n.Field] = n.Message
		}
	}
	assert.Equal(t, []string{"operator.affinity.nodeAffinity.x", "operator.resources.limits.cpu", "proxy.httpProxy"},
		slices.Sorted(maps.Keys(got)),
	)
	assert.Contains(t, got["operator.resources.limits.cpu"], "dropped: the Everest operator it configures is gone in v2")
	assert.Contains(t, got["proxy.httpProxy"], "dropped: v2's chart has no proxy values")
}

func TestBuildDeterministic(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)
	in := testInput(t, c, false)
	a, err := Build(t.Context(), c, in)
	require.NoError(t, err)
	b, err := Build(t.Context(), c, in)
	require.NoError(t, err)

	require.NoError(t, Write(in.Workdir, a))
	ha := a.Lock.PlanSHA256
	require.NoError(t, Write(in.Workdir, b))
	assert.Equal(t, ha, b.Lock.PlanSHA256, "planning the same cluster twice writes the same plan")

	read, sum, err := planfile.ReadPlan(in.Workdir)
	require.NoError(t, err)
	assert.Equal(t, ha, sum)
	assert.Len(t, read.Instances, 3)
	lock, _, err := planfile.ReadLock(in.Workdir)
	require.NoError(t, err)
	assert.Equal(t, ha, lock.PlanSHA256)
}

func TestBuildMonitoring(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, monitored(t)...)
	in := testInput(t, c, true)

	res, err := Build(t.Context(), c, in)
	require.NoError(t, err)

	require.Len(t, res.Plan.MonitoringDestinations, 1)
	assert.Equal(t, "mig-pmm", res.Plan.MonitoringDestinations[0].GetName())
	require.Len(t, res.Plan.Secrets.TokenCopies, 1)
	tc := res.Plan.Secrets.TokenCopies[0]
	assert.Equal(t, monitoring.TokenSecretName("mig-pmm"), tc.Target)
	assert.Equal(t, monitoring.SourceKey, tc.SourceKey)
	assert.Equal(t, monitoring.TargetKey, tc.TargetKey)
	assert.NotEmpty(t, tc.SourceSHA256)

	i := slices.IndexFunc(res.Plan.Instances, func(u *unstructured.Unstructured) bool { return u.GetName() == "mig-pxc" })
	require.GreaterOrEqual(t, i, 0)
	dests, found, err := unstructured.NestedSlice(res.Plan.Instances[i].Object, "spec", "monitoring", "destinations")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Len(t, dests, 1)

	exts := make([]string, 0, len(res.Lock.Extensions))
	for _, e := range res.Lock.Extensions {
		exts = append(exts, e.Extension)
	}
	assert.Equal(t, []string{"pxc", "psmdb", "postgresql", "pmm"}, exts)

	creates := 0
	for _, a := range res.Plan.Actions {
		if a.Step == "create-storages" && a.Verb == planfile.VerbCreate {
			creates++
		}
	}
	assert.Equal(t, 3, creates, "the BackupStorage, the token Secret and the MonitoringDestination")
}

func TestBuildWithoutMonitoringRelease(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, monitored(t)...)

	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		_, err := Build(t.Context(), c, testInput(t, c, false))
		require.ErrorIs(t, err, report.ErrBlocked)
		assert.ErrorContains(t, err, string(assess.NoMonitoringRelease))
	})
	t.Run("ignored", func(t *testing.T) {
		t.Parallel()
		in := testInput(t, c, false)
		in.Ignore = []assess.Code{assess.NoMonitoringRelease}
		res, err := Build(t.Context(), c, in)
		require.NoError(t, err)

		assert.Empty(t, res.Plan.MonitoringDestinations)
		assert.Empty(t, res.Plan.Secrets.TokenCopies)
		i := slices.IndexFunc(res.Plan.Databases, func(d planfile.DatabasePlan) bool { return d.Name == "mig-pxc" })
		require.GreaterOrEqual(t, i, 0)
		d := res.Plan.Databases[i]
		require.Len(t, d.Dropped, 1, "the plan of the database says its monitoring is dropped")
		assert.Equal(t, "spec.monitoring.monitoringConfigName", d.Dropped[0].Field)
		for _, path := range d.StripPaths {
			assert.NotContains(t, path, "/spec/pmm", "adopt turns v1's PMM off itself")
		}
		assert.Nil(t, instanceOf(t, res.Plan, d).Spec.Monitoring, "so adopt turns v1's PMM off")
		for _, other := range res.Plan.Databases {
			if other.Name != "mig-pxc" {
				for _, n := range other.Dropped {
					assert.NotContains(t, n.Field, "monitoring")
				}
			}
		}
	})
}

func TestBuildSecretCopies(t *testing.T) {
	t.Parallel()
	objs := installation(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "PerconaServerMongoDB" && u.GetName() == "mig-psmdb" {
			require.NoError(t, unstructured.SetNestedField(u.Object, "mig-psmdb-key", "spec", "secrets", "encryptionKey"))
		}
	}
	data := map[string][]byte{"encryption-key": []byte("c2VjcmV0")}
	objs = append(objs, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: v1test.DBNamespace, Name: "mig-psmdb-key"}, Data: data})
	c := v1test.NewClient(t, nil, objs...)

	res, err := Build(t.Context(), c, testInput(t, c, false))
	require.NoError(t, err)

	for _, d := range res.Plan.Databases {
		var copies []planfile.SecretCopy
		for _, sc := range d.SecretCopies {
			if sc.Target != names.CredentialsSecret(d.Engine, d.Name) {
				copies = append(copies, sc)
			}
		}
		if d.Name != "mig-psmdb" {
			assert.Empty(t, copies, d.Key())
			continue
		}
		require.Len(t, copies, 1, "the copies are in the plan of their database")
		sc := copies[0]
		assert.Equal(t, v1test.DBNamespace, sc.Namespace)
		assert.Equal(t, "mig-psmdb-key", sc.Source)
		assert.Equal(t, "mig-psmdb-mongodb-encryption-key", sc.Target)
		assert.Equal(t, DataSHA256(data), sc.SourceSHA256)
	}

	t.Run("a source missing", func(t *testing.T) {
		t.Parallel()
		c := v1test.NewClient(t, nil, objs[:len(objs)-1]...)
		_, err := Build(t.Context(), c, testInput(t, c, false))
		require.ErrorIs(t, err, report.ErrBlocked)
		assert.ErrorContains(t, err, "the Secret "+v1test.DBNamespace+"/mig-psmdb-key, which holds the key the data is encrypted with, doesn't exist")
	})
}

func TestBuildTokenSourceMissing(t *testing.T) {
	t.Parallel()
	objs := monitored(t)
	for i, o := range objs {
		if s, ok := o.(*corev1.Secret); ok && s.Name == "mig-pmm" && s.Namespace == v1test.DBNamespace {
			objs[i] = v1test.NewSecret(v1test.DBNamespace, "mig-pmm", "username", "password")
		}
	}
	c := v1test.NewClient(t, nil, objs...)
	_, err := Build(t.Context(), c, testInput(t, c, true))
	require.ErrorIs(t, err, report.ErrBlocked)
	assert.ErrorContains(t, err, "the Secret "+v1test.DBNamespace+"/mig-pmm, the credentials of a MonitoringConfig, has no key apiKey")
}

func TestBuildPMM2Monitoring(t *testing.T) {
	t.Parallel()
	objs := monitored(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "MonitoringConfig" && u.GetName() == "mig-pmm" {
			require.NoError(t, unstructured.SetNestedField(u.Object, "2.44.0", "status", "pmmServerVersion"))
		}
	}
	c := v1test.NewClient(t, nil, objs...)

	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		_, err := Build(t.Context(), c, testInput(t, c, true))
		require.ErrorIs(t, err, report.ErrBlocked)
		assert.ErrorContains(t, err, string(assess.PMM2Monitoring))
	})
	t.Run("ignored", func(t *testing.T) {
		t.Parallel()
		in := testInput(t, c, true)
		in.Ignore = []assess.Code{assess.PMM2Monitoring}
		res, err := Build(t.Context(), c, in)
		require.NoError(t, err)

		assert.Empty(t, res.Plan.MonitoringDestinations, "no PMM 3 destination for a PMM 2 server")
		assert.Empty(t, res.Plan.Secrets.TokenCopies, "no API key copied as a token")
		for _, d := range res.Plan.Databases {
			assert.Nil(t, instanceOf(t, res.Plan, d).Spec.Monitoring, d.Key())
			if d.Name != "mig-pxc" {
				assert.Empty(t, d.Dropped, d.Key())
				continue
			}
			require.Len(t, d.Dropped, 1, "the plan of the database says its monitoring is dropped")
			assert.Equal(t, "spec.monitoring.monitoringConfigName", d.Dropped[0].Field)
			assert.Contains(t, d.Dropped[0].Message, "PMM 2")
		}
		for _, a := range res.Plan.Actions {
			assert.NotEqual(t, "MonitoringDestination", a.Object.Kind)
		}
	})
	t.Run("ignored without a monitoring-pmm release", func(t *testing.T) {
		t.Parallel()
		in := testInput(t, c, false)
		in.Ignore = []assess.Code{assess.PMM2Monitoring}
		res, err := Build(t.Context(), c, in)
		require.NoError(t, err, "PMM 2 monitoring needs no monitoring-pmm release")
		assert.Empty(t, res.Plan.MonitoringDestinations)
	})
}

func TestBuildNoProvider(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)
	in := testInput(t, c, false)
	in.Selection = &providers.Result{Selections: []providers.Selection{{Extension: providers.PXC}}}

	_, err := Build(t.Context(), c, in)
	require.ErrorIs(t, err, report.ErrBlocked)
}

func TestBuildNoBackupClass(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)
	in := testInput(t, c, false)
	sel, charts := testSelection(
		release{providers.PXC, testChart(t, "provider-percona-xtradb-cluster", "0.6.0", "convert/instance/testdata/provider-pxc.yaml")},
		percona(t, false)[1], percona(t, false)[2],
	)
	in.Selection, in.Charts = sel, charts

	_, err := Build(t.Context(), c, in)
	require.ErrorContains(t, err, "installs no BackupClass")
}

// TestBuildRefusesPreGAProviderName checks that plan refuses a provider
// release whose Provider isn't named as in OpenEverest 2: adopt would
// write that name on every Instance of its engine.
func TestBuildRefusesPreGAProviderName(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)
	in := testInput(t, c, false)
	releases := percona(t, false)
	pxc := releases[0].chart
	for _, f := range pxc.Templates {
		f.Data = bytes.ReplaceAll(f.Data, []byte("name: percona-xtradb-cluster\n"), []byte("name: provider-percona-xtradb-cluster\n"))
	}
	in.Selection, in.Charts = testSelection(releases...)

	_, err := Build(t.Context(), c, in)
	require.ErrorContains(t, err, "installs the Provider provider-percona-xtradb-cluster, not percona-xtradb-cluster")
}

func TestBuildCoreChart(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, installation(t)...)

	t.Run("v1 chart", func(t *testing.T) {
		t.Parallel()
		in := testInput(t, c, false)
		in.Core.Path = coreChartDir(t, "1.17.1")
		_, err := Build(t.Context(), c, in)
		require.ErrorContains(t, err, "not openeverest with appVersion 2.x")
	})
	t.Run("development build", func(t *testing.T) {
		t.Parallel()
		in := testInput(t, c, false)
		in.Core = CoreChart{Version: "0.0.0"}
		_, err := Build(t.Context(), c, in)
		require.ErrorContains(t, err, "--core-chart")
	})
}

func TestBuildDatabaseNotAdmitted(t *testing.T) {
	t.Parallel()
	c := v1test.NewClient(t, nil, v1test.Installation(t)...)

	_, err := Build(t.Context(), c, testInput(t, c, false))
	require.ErrorIs(t, err, report.ErrBlocked, "a database the provider doesn't admit as it is blocks the plan")
	require.ErrorContains(t, err, "mig-psmdb")
	require.ErrorContains(t, err, "600m")
}

func TestDataSHA256(t *testing.T) {
	t.Parallel()
	a := DataSHA256(map[string][]byte{"a": []byte("bc"), "d": nil})
	assert.Equal(t, a, DataSHA256(map[string][]byte{"d": {}, "a": []byte("bc")}), "order doesn't matter")
	assert.NotEqual(t, a, DataSHA256(map[string][]byte{"ab": []byte("c"), "d": nil}), "keys and values are delimited")
	assert.Len(t, a, 64)
}
