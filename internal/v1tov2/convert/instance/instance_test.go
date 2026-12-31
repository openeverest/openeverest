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

package instance

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// pgAdoptionChanges are the fields of the PostgreSQL clusters the provider
// changes on adoption, which the conversion reports: pgBackRest's image,
// which isn't the catalog's default, and the requests the clusters leave
// unset, which the provider sets to the limits.
//
//nolint:gochecknoglobals // shared test expectations
var pgAdoptionChanges = []string{
	"backups.pgbackrest.image", "instances[0].resources.requests", "proxy.pgBouncer.resources.requests",
}

func TestConvert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		fixture  fixture
		provider string
		version  string
		topology string
		check    func(t *testing.T, in Input, spec oecorev1.InstanceSpec)
		copies   []SecretCopy
		dropped  []string
		changed  []string
		// skip are the fields the provider renders otherwise, which the
		// conversion reports as changed.
		skip []string
	}{
		{
			name:     "exported PXC",
			fixture:  exportedPXC,
			provider: "percona-xtradb-cluster",
			version:  "8.4.8",
			topology: topologyCluster,
			copies:   []SecretCopy{{Namespace: "everest", Source: "everest-secrets-mig-pxc", Target: "mig-pxc-credentials", Holds: holdsUsers}},
			check: func(t *testing.T, in Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				assert.Nil(t, spec.Parameters, "the cluster uses the operator's certificates")
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(1), *engine.Replicas)
				assert.Equal(t, resources("600m", "1G", "600m", "1G"), engine.Resources)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("2Gi")}, engine.Storage)
				assert.Equal(t, &oecorev1.Service{Type: corev1.ServiceTypeClusterIP}, engine.Service)
				assert.Equal(t, liveString(t, in, "spec", "pxc", "configuration"), configurationOf(t, engine))
				assert.Empty(t, engine.Image, "the bundle's image is the running one")

				proxy := spec.Components[componentProxy]
				assert.Equal(t, pxcHAProxy, proxy.Type)
				assert.Equal(t, int32(1), *proxy.Replicas)
				assert.Equal(t, resources("200m", "200M", "200m", "200M"), proxy.Resources, "not the provider's 200m and 256Mi")
				assert.Nil(t, proxy.Storage, "HAProxy holds no data")
				assert.Equal(t, liveString(t, in, "spec", "haproxy", "configuration"), configurationOf(t, proxy))
				assert.Empty(t, proxy.Image)
			},
			changed: []string{"PerconaXtraDBCluster everest/mig-pxc spec.haproxy.affinity.antiAffinityTopologyKey"},
			skip:    []string{"haproxy.affinity"},
		},
		{
			name:     "exported PSMDB replica set",
			fixture:  exportedPSMDB,
			provider: "percona-server-mongodb",
			version:  "7.0.43",
			topology: topologyReplicaSet,
			copies:   []SecretCopy{{Namespace: "everest", Source: "everest-secrets-mig-psmdb", Target: "mig-psmdb-credentials", Holds: holdsUsers}},
			check: func(t *testing.T, _ Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				assert.Nil(t, spec.Parameters, "v1 sets the default internal certificate name, which the provider uses too")
				assert.Nil(t, spec.Topology.Parameters)
				assert.Len(t, spec.Components, 2)
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(1), *engine.Replicas)
				assert.Equal(t, resources("600m", "1G", "", ""), engine.Resources, "raised from 500m in v1")
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("2Gi")}, engine.Storage)
				assert.Equal(t, psmdbDefaultConfiguration, configurationOf(t, engine))
				assert.Equal(t, corev1.ServiceTypeClusterIP, engine.Service.Type)
				assert.Empty(t, engine.Image)
				assert.Equal(t, resources("300m", "1G", "", ""), spec.Components[componentBackupAgent].Resources)
			},
		},
		{
			name:     "exported PostgreSQL",
			fixture:  exportedPG,
			provider: "percona-postgresql",
			version:  "17.11.1-3",
			topology: topologyCluster,
			check: func(t *testing.T, _ Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(1), *engine.Replicas)
				assert.Equal(t, resources("500m", "1G", "", ""), engine.Resources)
				assert.Equal(t, "track_commit_timestamp: \"on\"\n", configurationOf(t, engine),
					"on stays a string, or Patroni sees a changed parameter",
				)
				assert.Empty(t, engine.Image)

				proxy := spec.Components[componentProxy]
				assert.Empty(t, proxy.Type, "the provider's one proxy type")
				assert.Equal(t, int32(1), *proxy.Replicas)
				assert.Equal(t, resources("200m", "128M", "", ""), proxy.Resources)
				assert.Empty(t, proxy.Image, "the bundle has the cluster's PgBouncer, 1.25.2-8")
			},
			changed: []string{
				"PerconaPGCluster everest/mig-pg spec.backups.pgbackrest.image",
				"PerconaPGCluster everest/mig-pg spec.instances[0].resources.requests",
				"PerconaPGCluster everest/mig-pg spec.proxy.pgBouncer.resources.requests",
			},
			skip: pgAdoptionChanges,
		},
		{
			name:     "PXC with ProxySQL, custom users and certificates, a load balancer and a scheduling policy",
			fixture:  proxySQLPXC,
			provider: "percona-xtradb-cluster",
			version:  "8.0.42",
			topology: topologyCluster,
			check: func(t *testing.T, in Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				assert.JSONEq(t, `{"tls":{"certificateSecretName":"pxc-sql-tls","internalCertificateSecretName":"pxc-sql-tls-internal"}}`,
					string(spec.Parameters.Raw),
				)
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(3), *engine.Replicas)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("10Gi"), StorageClass: new("fast")}, engine.Storage)
				assert.Equal(t, policyAffinity(t, in, "pxc", "engine"), engine.SchedulingPolicy.Affinity)

				proxy := spec.Components[componentProxy]
				assert.Equal(t, pxcProxySQL, proxy.Type)
				assert.Equal(t, int32(2), *proxy.Replicas)
				assert.Equal(t, resources("600m", "1G", "600m", "1G"), proxy.Resources)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("2Gi"), StorageClass: new("fast")}, proxy.Storage)
				assert.Equal(t, policyAffinity(t, in, "pxc", "proxy"), proxy.SchedulingPolicy.Affinity)
				// The annotations as v1 rendered the config's template for
				// the cluster.
				want := &oecorev1.Service{
					Type: corev1.ServiceTypeLoadBalancer,
					Annotations: map[string]string{
						"external-dns.alpha.kubernetes.io/hostname":             "pxc-sql.db.example.com",
						"service.beta.kubernetes.io/aws-load-balancer-internal": "true",
					},
					LoadBalancerSourceRanges: []string{"10.0.0.0/8", "192.168.1.10/32"},
				}
				assert.Equal(t, want, proxy.Service)
			},
			copies: []SecretCopy{
				{Namespace: "team-a", Source: "pxc-sql-users", Target: "pxc-sql-credentials", Holds: holdsUsers},
				{Namespace: "team-a", Source: "pxc-sql-users", Target: "everest-secrets-pxc-sql", Holds: holdsUsers},
			},
			changed: []string{
				"DatabaseCluster team-a/pxc-sql spec.podSchedulingPolicyName",
				"DatabaseCluster team-a/pxc-sql spec.proxy.expose.loadBalancerConfigName",
			},
		},
		{
			name:     "sharded PSMDB with a load balancer and a scheduling policy",
			fixture:  shardedPSMDB,
			provider: "percona-server-mongodb",
			version:  "8.0.32",
			topology: topologySharded,
			check: func(t *testing.T, in Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				assert.JSONEq(t, `{"numShards":2}`, string(spec.Topology.Parameters.Raw))
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(3), *engine.Replicas)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("20Gi"), StorageClass: new("standard")}, engine.Storage)
				assert.Equal(t, resources("1", "2G", "", ""), engine.Resources)
				assert.Equal(t, policyAffinity(t, in, "psmdb", "engine"), engine.SchedulingPolicy.Affinity)
				assert.Nil(t, engine.Service, "clients reach the shards through mongos")

				cfg := spec.Components[componentConfigServer]
				assert.Equal(t, int32(3), *cfg.Replicas)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("20Gi"), StorageClass: new("standard")}, cfg.Storage)
				assert.Equal(t, &corev1.ResourceRequirements{}, cfg.Resources, "v1 leaves the config servers without limits, which {} keeps")
				assert.Nil(t, cfg.Parameters)
				assert.Equal(t, policyAffinity(t, in, "psmdb", "configServer"), cfg.SchedulingPolicy.Affinity)

				mongos := spec.Components[componentProxy]
				assert.Equal(t, int32(2), *mongos.Replicas)
				assert.Equal(t, resources("600m", "1G", "", ""), mongos.Resources)
				assert.Equal(t, requiredAntiAffinity(corev1.LabelHostname, nil), mongos.SchedulingPolicy,
					"v1's mongos runs with the operator's anti-affinity, which 0.8.0 renders only when the Instance says it",
				)
				assert.Equal(t, corev1.ServiceTypeLoadBalancer, mongos.Service.Type)
				assert.Equal(t, "mongo-shard.db.example.com", mongos.Service.Annotations["external-dns.alpha.kubernetes.io/hostname"])
				assert.Equal(t, oecorev1.SourceRanges{"203.0.113.0/24"}, mongos.Service.LoadBalancerSourceRanges)
			},
			copies: []SecretCopy{
				{Namespace: "team-b", Source: "mongo-shard-creds", Target: "mongo-shard-credentials", Holds: holdsUsers},
				{Namespace: "team-b", Source: "mongo-shard-creds", Target: "everest-secrets-mongo-shard", Holds: holdsUsers},
			},
			changed: []string{
				"DatabaseCluster team-b/mongo-shard spec.podSchedulingPolicyName",
				"DatabaseCluster team-b/mongo-shard spec.proxy.expose.loadBalancerConfigName",
				"PerconaServerMongoDB team-b/mongo-shard spec.sharding.configsvrReplSet.configuration",
			},
			skip: []string{"sharding.configsvrReplSet.configuration"},
		},
		{
			name:     "tuned PostgreSQL with a load balancer and a scheduling policy",
			fixture:  tunedPG,
			provider: "percona-postgresql",
			version:  "16.13-1",
			topology: topologyCluster,
			check: func(t *testing.T, in Input, spec oecorev1.InstanceSpec) {
				t.Helper()
				engine := spec.Components[componentEngine]
				assert.Equal(t, int32(3), *engine.Replicas)
				assert.Equal(t, &oecorev1.Storage{Size: resource.MustParse("50Gi"), StorageClass: new("fast")}, engine.Storage)
				assert.Equal(t, policyAffinity(t, in, "postgresql", "engine"), engine.SchedulingPolicy.Affinity)
				want := `archive_timeout: 0
jit: "off"
log_connections: "off"
log_line_prefix: '%m [%p] '
max_connections: 200
random_page_cost: 1.1
search_path: '"$user", public'
shared_buffers: 1GB
track_commit_timestamp: "on"
wal_level: logical
`
				assert.Equal(t, want, configurationOf(t, engine))

				proxy := spec.Components[componentProxy]
				assert.Equal(t, int32(2), *proxy.Replicas)
				assert.Equal(t, "percona/percona-pgbouncer:1.25.0-1", proxy.Image)
				assert.Equal(t, "max_client_conn: \"1000\"\npool_mode: transaction\nserver_reset_query_always: \"1\"\n",
					configurationOf(t, proxy),
				)
				assert.Equal(t, corev1.ServiceTypeLoadBalancer, proxy.Service.Type)
			},
			changed: []string{
				"DatabaseCluster team-c/pg-tuned spec.podSchedulingPolicyName",
				"DatabaseCluster team-c/pg-tuned spec.proxy.expose.loadBalancerConfigName",
				"PerconaPGCluster team-c/pg-tuned spec.backups.pgbackrest.image",
				"PerconaPGCluster team-c/pg-tuned spec.instances[0].resources.requests",
				"PerconaPGCluster team-c/pg-tuned spec.proxy.pgBouncer.image",
				"PerconaPGCluster team-c/pg-tuned spec.proxy.pgBouncer.resources.requests",
			},
			skip: pgAdoptionChanges,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			res, err := Convert(in)
			require.NoError(t, err)

			inst := res.Instance
			assert.Equal(t, in.Database.Name, inst.Name)
			assert.Equal(t, in.Database.Namespace, inst.Namespace)
			annotations := map[string]string{
				AnnotationAdoptedFrom:    "databasecluster.everest.percona.com/" + in.Database.Name,
				AnnotationAdoptedFromUID: string(in.Database.Object.GetUID()),
			}
			assert.Equal(t, annotations, inst.Annotations)
			assert.Equal(t, tt.provider, inst.Spec.ProviderRef.Name)
			assert.Equal(t, tt.version, inst.Spec.Version)
			assert.Equal(t, tt.topology, inst.Spec.Topology.Type)
			assert.Nil(t, inst.Spec.Backup, "backups are converted by #3914")
			assert.Nil(t, inst.Spec.Monitoring, "monitoring is converted by convert/monitoring")
			tt.check(t, in, inst.Spec)
			assertExplicitSizing(t, in, inst.Spec)

			assert.Equal(t, tt.copies, res.SecretCopies)
			assert.Equal(t, tt.dropped, noteFields(res.Dropped), "dropped")
			assert.Equal(t, tt.changed, noteFields(res.Changed), "changed")

			admit(t, inst, in.Provider)
			rendersLive(t, in, res, tt.skip...)
		})
	}
}

// TestConvertWithoutV1Resources converts clusters whose DatabaseCluster sets
// no resources, with the custom resource v1 renders for them: the v1
// operator's own values where it has some, and no limits where it has none.
// The Instance carries either explicitly, no limits as {}. The comparison
// with want is what pins {}: the providers render {} and unset alike, so
// rendersLive only checks that adopting changes nothing.
func TestConvertWithoutV1Resources(t *testing.T) {
	t.Parallel()

	// v1 1.17's operator renders these (internal/controller/everest/providers):
	// pxc/applier.go defaultSpec, pxc/haproxy_configs.go for a small engine,
	// and pg/applier.go defaultSpec.
	pxcEngine := map[string]any{
		"limits":   map[string]any{"cpu": "600m", "memory": "1G"},
		"requests": map[string]any{"cpu": "600m", "memory": "1G"},
	}
	smallHAProxy := map[string]any{
		"limits":   map[string]any{"cpu": "200m", "memory": "204Mi"},
		"requests": map[string]any{"cpu": "190m", "memory": "195Mi"},
	}
	proxySQL := map[string]any{"limits": map[string]any{"cpu": "600m", "memory": "1G"}}
	pgBouncer := map[string]any{"limits": map[string]any{"cpu": "200m", "memory": "128Mi"}}
	noLimits := map[string]any{"limits": make(map[string]any)}

	tests := []struct {
		name    string
		fixture fixture
		// cr are the resources v1 renders, by field of the custom resource.
		cr   map[string]any
		want map[string]*corev1.ResourceRequirements
		skip []string
	}{
		{
			name:    "PXC with HAProxy",
			fixture: exportedPXC,
			cr:      map[string]any{"spec.pxc.resources": pxcEngine, "spec.haproxy.resources": smallHAProxy},
			want: map[string]*corev1.ResourceRequirements{
				componentEngine: resources("600m", "1G", "600m", "1G"),
				componentProxy: {
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("204Mi")},
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("190m"), corev1.ResourceMemory: resource.MustParse("195Mi")},
				},
			},
			skip: []string{"haproxy.affinity"},
		},
		{
			name:    "PXC with ProxySQL",
			fixture: proxySQLPXC,
			cr:      map[string]any{"spec.pxc.resources": pxcEngine, "spec.proxysql.resources": proxySQL},
			want: map[string]*corev1.ResourceRequirements{
				componentEngine: resources("600m", "1G", "600m", "1G"),
				componentProxy:  resources("600m", "1G", "", ""),
			},
		},
		{
			// Provider percona-server-mongodb 0.8.0 admits an engine without
			// limits; the releases before refuse it (TestConvertRefuses).
			name:    "PSMDB",
			fixture: exportedPSMDB,
			cr:      map[string]any{"spec.replsets[0].resources": noLimits},
			want: map[string]*corev1.ResourceRequirements{
				componentEngine:      {},
				componentBackupAgent: resources("300m", "1G", "", ""),
			},
		},
		{
			name:    "sharded PSMDB",
			fixture: shardedPSMDB,
			cr: map[string]any{
				"spec.replsets[0].resources": noLimits, "spec.replsets[1].resources": noLimits,
				"spec.sharding.mongos.resources": noLimits,
			},
			want: map[string]*corev1.ResourceRequirements{
				componentEngine:       {},
				componentConfigServer: {},
				componentProxy:        {},
				componentBackupAgent:  resources("300m", "1G", "", ""),
			},
			skip: []string{"sharding.configsvrReplSet.configuration"},
		},
		{
			name:    "PostgreSQL",
			fixture: exportedPG,
			cr:      map[string]any{"spec.instances[0].resources": noLimits, "spec.proxy.pgBouncer.resources": pgBouncer},
			want: map[string]*corev1.ResourceRequirements{
				componentEngine: {},
				componentProxy:  {Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("128Mi")}},
			},
			skip: pgAdoptionChanges,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			dc := in.Database.Object.Object
			unstructured.RemoveNestedField(dc, "spec", "engine", "resources")
			unstructured.RemoveNestedField(dc, "spec", "proxy", "resources")
			for path, value := range tt.cr {
				set(in.Database.Percona.Object.Object, path, value)
			}

			res, err := Convert(in)
			require.NoError(t, err)
			spec := res.Instance.Spec
			got := make(map[string]*corev1.ResourceRequirements, len(spec.Components))
			for name, component := range spec.Components {
				got[name] = component.Resources
			}
			assert.Equal(t, tt.want, got)
			assertExplicitSizing(t, in, spec)

			admit(t, res.Instance, in.Provider)
			rendersLive(t, in, res, tt.skip...)
		})
	}
}

// TestConvertBackupAgentWithoutResources converts a MongoDB cluster whose
// backup agent has no CPU or memory limits. The Instance carries the ones v1
// renders for an agent, and the conversion reports the change only when the
// agent runs.
func TestConvertBackupAgentWithoutResources(t *testing.T) {
	t.Parallel()

	const field = "PerconaServerMongoDB everest/mig-psmdb spec.backup.resources"
	for _, tt := range []struct {
		name      string
		resources any
		disabled  bool
		changed   []string
		dropped   []string
	}{
		{name: "unset", changed: []string{field}},
		{name: "empty", resources: make(map[string]any), changed: []string{field}},
		{
			name:      "only a resource the provider doesn't set",
			resources: map[string]any{"limits": map[string]any{"ephemeral-storage": "1Gi"}},
			changed:   []string{field},
			dropped:   []string{field + ".limits.ephemeral-storage"},
		},
		{name: "backups disabled, so no agent runs", disabled: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := exportedPSMDB.input(t)
			set(in.Database.Percona.Object.Object, "spec.backup.resources", tt.resources)
			if tt.disabled {
				set(in.Database.Percona.Object.Object, "spec.backup.enabled", false)
			}
			res, err := Convert(in)
			require.NoError(t, err)

			agent := res.Instance.Spec.Components[componentBackupAgent]
			assert.Equal(t, resources("300m", "1G", "", ""), agent.Resources)
			assert.Equal(t, tt.changed, noteFields(res.Changed))
			assert.Equal(t, tt.dropped, noteFields(res.Dropped))
			assertExplicitSizing(t, in, res.Instance.Spec)
			admit(t, res.Instance, in.Provider)
			rendersLive(t, in, res, "backup.resources")
		})
	}
}

// TestConvertRaisesProxySQLMemory converts ProxySQL clusters below the 1G of
// memory the PXC provider admits, which the Instance raises, checking the
// limit or, without one, the request.
func TestConvertRaisesProxySQLMemory(t *testing.T) {
	t.Parallel()

	const field = "PerconaXtraDBCluster team-a/pxc-sql spec.proxysql.resources"
	list := func(cpu, memory string) map[string]any { return map[string]any{"cpu": cpu, "memory": memory} }
	for _, tt := range []struct {
		name      string
		resources map[string]any
		want      *corev1.ResourceRequirements
		changed   string
	}{
		{
			name:      "a limit below 1G",
			resources: map[string]any{"limits": list("600m", "512M"), "requests": list("600m", "512M")},
			want: &corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("600m"), corev1.ResourceMemory: resource.MustParse("1G")},
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("600m"), corev1.ResourceMemory: resource.MustParse("512M")},
			},
			changed: field + ".limits.memory",
		},
		{
			name:      "a request below 1G without a limit",
			resources: map[string]any{"requests": list("100m", "256Mi")},
			want:      &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("1G")}},
			changed:   field + ".requests.memory",
		},
		{
			name:      "a limit of 1G and a smaller request",
			resources: map[string]any{"limits": list("600m", "1G"), "requests": list("100m", "256Mi")},
			want:      resources("600m", "1G", "100m", "256Mi"),
		},
		{name: "no CPU floor", resources: map[string]any{"limits": list("100m", "2G")}, want: resources("100m", "2G", "", "")},
		{name: "no resources", resources: nil, want: &corev1.ResourceRequirements{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := proxySQLPXC.input(t)
			set(in.Database.Percona.Object.Object, "spec.proxysql.resources", tt.resources)
			res, err := Convert(in)
			require.NoError(t, err)

			assert.Equal(t, tt.want, res.Instance.Spec.Components[componentProxy].Resources)
			var raised []string
			for _, f := range noteFields(res.Changed) {
				if strings.HasPrefix(f, field) {
					raised = append(raised, f)
				}
			}
			if tt.changed == "" {
				assert.Empty(t, raised)
				rendersLive(t, in, res)
				return
			}
			assert.Equal(t, []string{tt.changed}, raised)
			rendersLive(t, in, res, "proxysql.resources")
		})
	}
}

// TestConvertPostgreSQLRequestsEqualToLimits converts PostgreSQL clusters
// whose requests equal their limits. The Instance leaves those requests out,
// since the provider sets them to the limits, and keeps the others.
func TestConvertPostgreSQLRequestsEqualToLimits(t *testing.T) {
	t.Parallel()

	in := tunedPG.input(t)
	cr := in.Database.Percona.Object.Object
	set(cr, "spec.instances[0].resources", map[string]any{
		"limits":   map[string]any{"cpu": "2", "memory": "4G"},
		"requests": map[string]any{"cpu": "1", "memory": "4G"},
	})
	set(cr, "spec.proxy.pgBouncer.resources", map[string]any{
		"limits":   map[string]any{"cpu": "500m", "memory": "256M"},
		"requests": map[string]any{"cpu": "500m", "memory": "256M"},
	})
	res, err := Convert(in)
	require.NoError(t, err)

	components := res.Instance.Spec.Components
	engine := &corev1.ResourceRequirements{
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4G")},
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
	}
	assert.Equal(t, engine, components[componentEngine].Resources)
	assert.Equal(t, resources("500m", "256M", "", ""), components[componentProxy].Resources)
	assert.NotContains(t, noteFields(res.Changed), "PerconaPGCluster team-c/pg-tuned spec.instances[0].resources.requests",
		"the cluster sets every request",
	)
	assert.NotContains(t, noteFields(res.Changed), "PerconaPGCluster team-c/pg-tuned spec.proxy.pgBouncer.resources.requests")
	rendersLive(t, in, res, "backups.pgbackrest.image")
}

// assertExplicitSizing asserts the Instance carries every sizing value
// itself, as spec 015 §4.9 requires of the conversion, so it says what the
// cluster runs whatever a provider does with a value left out: {} for no
// limits, and the storage size the providers require.
func assertExplicitSizing(t *testing.T, in Input, spec oecorev1.InstanceSpec) {
	t.Helper()
	withoutReplicas := []string{"backupAgent"}
	assert.NotContains(t, spec.Components, "hidden", "v1 has no hidden members")
	for name, component := range spec.Components {
		if !slices.Contains(withoutReplicas, name) {
			assert.NotNilf(t, component.Replicas, "components[%s].replicas", name)
		}
		assert.NotNilf(t, component.Resources, "components[%s].resources", name)
	}
	for _, name := range []string{componentEngine, componentConfigServer} {
		component, ok := spec.Components[name]
		if !ok {
			continue
		}
		if assert.NotNilf(t, component.Storage, "components[%s].storage", name) {
			assert.Falsef(t, component.Storage.Size.IsZero(), "components[%s].storage.size", name)
		}
	}
	require.Contains(t, spec.Components, componentEngine)
	if in.Database.Engine == inventory.EnginePXC {
		assert.NotEmpty(t, spec.Components[componentProxy].Type, "components[proxy].type: the PXC provider has two")
	}
	if spec.Topology.Type == topologySharded {
		require.NotNil(t, spec.Topology.Parameters)
		var params map[string]any
		require.NoError(t, json.Unmarshal(spec.Topology.Parameters.Raw, &params))
		assert.Positive(t, params["numShards"], "topology.parameters.numShards")
		assert.Contains(t, spec.Components, componentConfigServer)
		assert.Contains(t, spec.Components, componentProxy)
	}
	exposed := componentProxy
	if spec.Topology.Type == topologyReplicaSet {
		exposed = componentEngine
	}
	if want := in.Database.Proxy.ExposeType; want != "" {
		if svc := spec.Components[exposed].Service; assert.NotNilf(t, svc, "components[%s].service", exposed) {
			assert.Equalf(t, corev1.ServiceType(want), svc.Type, "components[%s].service.type", exposed)
		}
	}
}

func TestConvertRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		fixture fixture
		mutate  func(t *testing.T, in *Input)
		err     string
	}{
		{
			name:    "no bundle has the engine build",
			fixture: exportedPXC,
			mutate:  func(_ *testing.T, in *Input) { in.Database.EngineVersion = "8.4.99-1" },
			err:     "provider percona-xtradb-cluster has no version bundle with engine 8.4.99-1",
		},
		{
			name:    "the PXC provider can't keep the engine's image",
			fixture: exportedPXC,
			mutate:  setCR("spec.pxc.image", "registry.example.com/percona/percona-xtradb-cluster:8.4.8-8.1"),
			err:     "spec.pxc.image is registry.example.com/percona/percona-xtradb-cluster:8.4.8-8.1, but provider percona-xtradb-cluster runs the engine with percona/percona-xtradb-cluster:8.4.8-8.1 in version bundle 8.4.8 and can't keep another image",
		},
		{
			name:    "the PXC provider can't keep HAProxy's image",
			fixture: exportedPXC,
			mutate:  setCR("spec.haproxy.image", "percona/haproxy:2.8.15"),
			err:     "spec.haproxy.image is percona/haproxy:2.8.15, but provider percona-xtradb-cluster runs the proxy with percona/haproxy:2.8.18-1 in version bundle 8.4.8 and can't keep another image: adopting would change it. If the cluster's crVersion upgrade is pending in v1, run it first",
		},
		{
			name:    "the MongoDB provider can't keep the backup agent's image",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.backup.image", "percona/percona-backup-mongodb:2.12.0"),
			err:     "spec.backup.image is percona/percona-backup-mongodb:2.12.0, but provider percona-server-mongodb runs the backupAgent with percona/percona-backup-mongodb:2.15.0 in version bundle 7.0.43 and can't keep another image: adopting would change it, which restarts the database pods: the backup agent runs in them. If the cluster's crVersion upgrade is pending in v1",
		},
		{
			name:    "a Provider that would replace a data-bearing field with its default",
			fixture: exportedPXC,
			mutate: func(_ *testing.T, in *Input) {
				delete(in.Provider.Spec.Topologies[topologyCluster].Components[componentProxy].SupportedFields.OpenAPIV3Schema.Properties, "resources")
			},
			err: "the cluster topology of provider percona-xtradb-cluster doesn't take components[proxy].resources, so adopting would replace the cluster's spec.haproxy.resources with the provider's default",
		},
		{
			name:    "MongoDB below the provider's minimum CPU",
			fixture: exportedPSMDBAsIs,
			mutate:  func(*testing.T, *Input) {},
			err:     "spec.replsets[0].resources.limits.cpu is 500m, and provider percona-server-mongodb 0.8.0 admits at least 600m: raise the database's CPU to at least 600m in v1 first",
		},
		{
			name:    "MongoDB below the minimum memory of an older provider release",
			fixture: exportedPSMDB,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				in.Provider.Spec.Release.Version = "0.6.1"
				setCR("spec.replsets[0].resources.limits.memory", "512M")(t, in)
			},
			err: "spec.replsets[0].resources.limits.memory is 512M, and provider percona-server-mongodb 0.6.1 admits at least 512Mi",
		},
		{
			name:    "MongoDB without limits, against a provider release that requires them",
			fixture: exportedPSMDB,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				in.Provider.Spec.Release.Version = "0.7.3"
				setCR("spec.replsets[0].resources", map[string]any{"limits": make(map[string]any)})(t, in)
			},
			err: "spec.replsets[0].resources.limits.cpu is not set, and provider percona-server-mongodb 0.7.3 requires it, at least 600m",
		},
		{
			name:    "MongoDB with a CPU limit and no memory limit",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].resources", map[string]any{"limits": map[string]any{"cpu": "1"}}),
			err:     "spec.replsets[0].resources sets resources without a memory limit, and provider percona-server-mongodb 0.8.0 admits the engine's resources only with one: set a memory limit on the engine in v1 first",
		},
		{
			name:    "MongoDB below the provider's minimum storage",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].volumeSpec.persistentVolumeClaim.resources.requests.storage", "900M"),
			err:     "spec.replsets[0].volumeSpec.persistentVolumeClaim.resources.requests.storage is 900M, and provider percona-server-mongodb 0.8.0 admits at least 1G: expand the database's storage to at least 1G in v1 first",
		},
		{
			name:    "MongoDB with an even number of members",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].size", int64(2)),
			err:     "spec.replsets[0].size is 2, and provider percona-server-mongodb 0.8.0 admits an odd number of members: scale the database to 1 or 3 nodes in v1 first",
		},
		{
			name:    "MongoDB with fewer than three config servers",
			fixture: shardedPSMDB,
			mutate:  setCR("spec.sharding.configsvrReplSet.size", int64(1)),
			err:     "spec.sharding.configsvrReplSet.size is 1, and provider percona-server-mongodb 0.8.0 admits at least 3 config servers",
		},
		{
			name:    "MongoDB with a name the provider refuses",
			fixture: exportedPSMDB,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				in.Database.Name = "a-mongodb-name-too-long"
				setCR("spec.secrets.sslInternal", in.Database.Name+"-ssl-internal")(t, in)
			},
			err: "provider percona-server-mongodb 0.8.0 admits a name of at most 22 characters, and a-mongodb-name-too-long has 23: restore a backup of the database into one with a shorter name in v1 first",
		},
		{
			name:    "a name the Instance CRD refuses",
			fixture: exportedPXC,
			mutate:  func(_ *testing.T, in *Input) { in.Database.Name = "db.prod" },
			err:     "an Instance name must be an RFC 1035 label of at most 63 characters, and db.prod isn't one: restore a backup of the database into one with such a name in v1 first",
		},
		{
			name:    "a volume that isn't a persistent volume claim",
			fixture: exportedPXC,
			mutate:  setCR("spec.pxc.volumeSpec", map[string]any{"emptyDir": make(map[string]any)}),
			err:     "spec.pxc.volumeSpec.persistentVolumeClaim is not set: the provider gives the engine a persistent volume claim",
		},
		{
			name:    "a config server volume without a size",
			fixture: shardedPSMDB,
			mutate:  setCR("spec.sharding.configsvrReplSet.volumeSpec.persistentVolumeClaim.resources", make(map[string]any)),
			err:     "spec.sharding.configsvrReplSet.volumeSpec.persistentVolumeClaim.resources.requests.storage is not set",
		},
		{
			name:    "no proxy",
			fixture: exportedPXC,
			mutate:  setCR("spec.haproxy.enabled", false),
			err:     "neither spec.haproxy nor spec.proxysql is enabled",
		},
		{
			name:    "an arbiter",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].arbiter.enabled", true),
			err:     "spec.replsets[0].arbiter is enabled, which v1 doesn't set and the conversion doesn't carry",
		},
		{
			name:    "a replica set the provider names otherwise",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].name", "main"),
			err:     `spec.replsets[0] is named "main", and provider percona-server-mongodb names it rs0`,
		},
		{
			name:    "shards that differ",
			fixture: shardedPSMDB,
			mutate:  setCR("spec.replsets[1].size", int64(5)),
			err:     "spec.replsets[1].size differs from spec.replsets[0].size",
		},
		{
			name:    "a certificate the MongoDB operator manages under another name",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.secrets.ssl", "mine"),
			err:     "spec.secrets.ssl names mine while the operator manages the certificates",
		},
		{
			name:    "an internal certificate without a certificate",
			fixture: exportedPXC,
			mutate:  setCR("spec.sslInternalSecretName", "mine-internal"),
			err:     "the custom resource names the internal certificate Secret mine-internal without a certificate Secret",
		},
		{
			name:    "a PostgreSQL certificate without a replication certificate",
			fixture: exportedPG,
			mutate:  setCR("spec.secrets.customTLSSecret", map[string]any{"name": "mine"}),
			err:     "spec.secrets.customTLSSecret is set without spec.secrets.customReplicationTLSSecret",
		},
		{
			name:    "two PostgreSQL instance sets",
			fixture: exportedPG,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				sets := list(in.Database.Percona.Object.Object, "spec", "instances")
				set(in.Database.Percona.Object.Object, "spec.instances", append(sets, map[string]any{"name": "instance2"}))
			},
			err: "spec.instances has 2 instance sets, and provider percona-postgresql renders one, instance1",
		},
		{
			name:    "a PostgreSQL major the bundle doesn't have",
			fixture: exportedPG,
			mutate:  setCR("spec.postgresVersion", int64(16)),
			err:     `spec.postgresVersion is 16, and provider percona-postgresql derives "17" from engine 17.11.1-3`,
		},
		{
			name:    "no custom resource",
			fixture: exportedPXC,
			mutate:  func(_ *testing.T, in *Input) { in.Database.Percona = nil },
			err:     "convert DatabaseCluster everest/mig-pxc: it has no Percona custom resource",
		},
		{
			name:    "an engine without a provider",
			fixture: exportedPXC,
			mutate:  func(_ *testing.T, in *Input) { in.Database.Engine = "redis" },
			err:     `engine "redis" has no v2 provider`,
		},
		{
			name:    "a provider for another engine",
			fixture: exportedPXC,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				in.Database.Engine = inventory.EnginePSMDB
			},
			err: "its custom resource is a pxc.percona.com/v1, Kind=PerconaXtraDBCluster, not a psmdb.percona.com/v1, Kind=PerconaServerMongoDB",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			tt.mutate(t, &in)
			_, err := Convert(in)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.err)
		})
	}
}

func TestConvertTLS(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		fixture fixture
		mutate  func(t *testing.T, in *Input)
		want    string
		changed []string
		skip    []string
	}{
		{
			name:    "PXC with TLS disabled",
			fixture: exportedPXC,
			mutate:  setCR("spec.tls", map[string]any{"enabled": false}),
			want:    `{"tls":{"mode":"disabled"}}`,
			skip:    []string{"haproxy.affinity"},
		},
		{
			name:    "PXC with the default certificate name set",
			fixture: exportedPXC,
			mutate:  setCR("spec.sslSecretName", "mig-pxc-ssl"),
			want:    `{"tls":{"certificateSecretName":"mig-pxc-ssl"}}`,
			skip:    []string{"haproxy.affinity"},
		},
		{
			name:    "PXC with an issuer and names",
			fixture: exportedPXC,
			mutate: setCR("spec.tls", map[string]any{
				"issuerConf": map[string]any{"name": "ca", "kind": "ClusterIssuer"},
				"SANs":       []any{"db.example.com"},
			}),
			want: `{"tls":{"issuer":{"name":"ca","kind":"ClusterIssuer"},"additionalNames":["db.example.com"]}}`,
			skip: []string{"haproxy.affinity"},
		},
		{
			name:    "MongoDB with TLS disabled",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.tls", map[string]any{"mode": "disabled"}),
			want:    `{"tls":{"mode":"disabled"}}`,
		},
		{
			name:    "MongoDB with certificates the operator leaves alone",
			fixture: exportedPSMDB,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				setCR("spec.tls", map[string]any{"mode": "requireTLS", "certManagementPolicy": "userProvidedOnly"})(t, in)
				setCR("spec.secrets.ssl", "mine")(t, in)
				setCR("spec.secrets.sslInternal", "mine-internal")(t, in)
			},
			want: `{"tls":{"mode":"requireTLS","certificateSecretName":"mine","internalCertificateSecretName":"mine-internal"}}`,
		},
		{
			name:    "MongoDB in allowTLS mode",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.tls", map[string]any{"mode": "allowTLS"}),
			changed: []string{"PerconaServerMongoDB everest/mig-psmdb spec.tls.mode"},
			skip:    []string{"tls.mode"},
		},
		{
			name:    "PostgreSQL requiring TLS with its own certificates",
			fixture: exportedPG,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				setCR("spec.tlsOnly", true)(t, in)
				setCR("spec.secrets", map[string]any{
					"customTLSSecret":            map[string]any{"name": "mine"},
					"customReplicationTLSSecret": map[string]any{"name": "mine-replication"},
				})(t, in)
			},
			want: `{"tls":{"mode":"requireTLS","certificateSecretName":"mine","internalCertificateSecretName":"mine-replication"}}`,
			skip: pgAdoptionChanges,
		},
		{
			name:    "PostgreSQL with its own root CA",
			fixture: exportedPG,
			mutate:  setCR("spec.secrets", map[string]any{"customRootCATLSSecret": map[string]any{"name": "root-ca"}}),
			want:    `{"tls":{"rootCASecretName":"root-ca"}}`,
			skip:    pgAdoptionChanges,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			tt.mutate(t, &in)
			res, err := Convert(in)
			require.NoError(t, err)

			if tt.want == "" {
				assert.Nil(t, res.Instance.Spec.Parameters)
			} else {
				require.NotNil(t, res.Instance.Spec.Parameters)
				assert.JSONEq(t, tt.want, string(res.Instance.Spec.Parameters.Raw))
			}
			for _, field := range tt.changed {
				assert.Contains(t, noteFields(res.Changed), field)
			}
			admit(t, res.Instance, in.Provider)
			rendersLive(t, in, res, tt.skip...)
		})
	}
}

func TestConvertReportsWhatTheProviderDoesNotRender(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		fixture fixture
		mutate  func(t *testing.T, in *Input)
		dropped []string
		changed []string
		// gone are the changes reported without the mutation that it
		// undoes.
		gone []string
	}{
		{
			name:    "a load balancer for HAProxy's replicas",
			fixture: exportedPXC,
			mutate:  setCR("spec.haproxy.exposeReplicas", map[string]any{"type": "LoadBalancer"}),
			dropped: []string{"spec.haproxy.exposeReplicas"},
		},
		{
			name:    "a PXC anti-affinity key the provider doesn't use",
			fixture: exportedPXC,
			mutate:  setCR("spec.pxc.affinity", map[string]any{"antiAffinityTopologyKey": "topology.kubernetes.io/zone"}),
			dropped: []string{"spec.pxc.affinity.antiAffinityTopologyKey"},
		},
		{
			name:    "HAProxy pods allowed to share a node",
			fixture: exportedPXC,
			mutate:  setCR("spec.haproxy.affinity", map[string]any{"antiAffinityTopologyKey": "none"}),
			gone:    []string{"spec.haproxy.affinity.antiAffinityTopologyKey"},
		},
		{
			name:    "MongoDB resources other than CPU and memory",
			fixture: exportedPSMDB,
			mutate:  setCR("spec.replsets[0].resources.limits.ephemeral-storage", "1Gi"),
			dropped: []string{"spec.replsets[0].resources.limits.ephemeral-storage"},
		},
		{
			name:    "Patroni settings other than the PostgreSQL parameters",
			fixture: exportedPG,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				setCR("spec.patroni.dynamicConfiguration.loop_wait", int64(10))(t, in)
				setCR("spec.patroni.dynamicConfiguration.postgresql.use_slots", false)(t, in)
			},
			dropped: []string{
				"spec.patroni.dynamicConfiguration.loop_wait",
				"spec.patroni.dynamicConfiguration.postgresql.use_slots",
			},
		},
		{
			name:    "PgBouncer settings other than the global ones",
			fixture: exportedPG,
			mutate:  setCR("spec.proxy.pgBouncer.config.databases", map[string]any{"app": "host=elsewhere"}),
			dropped: []string{"spec.proxy.pgBouncer.config.databases"},
		},
		{
			name:    "PostgreSQL users other than postgres",
			fixture: exportedPG,
			mutate: func(t *testing.T, in *Input) {
				t.Helper()
				users := list(in.Database.Percona.Object.Object, "spec", "users")
				set(in.Database.Percona.Object.Object, "spec.users", append(users, map[string]any{"name": "app"}))
			},
			dropped: []string{"spec.users[1]"},
		},
		{
			name:    "a PostgreSQL primary exposed differently from its replicas",
			fixture: exportedPG,
			mutate:  setCR("spec.exposeReplicas", map[string]any{"type": "NodePort"}),
			dropped: []string{"spec.exposeReplicas"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			before, err := Convert(tt.fixture.input(t))
			require.NoError(t, err)
			tt.mutate(t, &in)
			res, err := Convert(in)
			require.NoError(t, err)

			changed := slices.DeleteFunc(noteFields(before.Changed), func(f string) bool {
				return slices.Contains(qualified(in, tt.gone), f)
			})
			assert.ElementsMatch(t, append(noteFields(before.Dropped), qualified(in, tt.dropped)...), noteFields(res.Dropped))
			assert.ElementsMatch(t, append(changed, qualified(in, tt.changed)...), noteFields(res.Changed))
			admit(t, res.Instance, in.Provider)
		})
	}
}

func TestConvertPinsImagesTheProviderKeeps(t *testing.T) {
	t.Parallel()

	in := exportedPSMDB.input(t)
	setCR("spec.image", "registry.example.com/percona/percona-server-mongodb:7.0.43-23")(t, &in)
	res, err := Convert(in)
	require.NoError(t, err)

	assert.Equal(t, "registry.example.com/percona/percona-server-mongodb:7.0.43-23", res.Instance.Spec.Components[componentEngine].Image)
	assert.Equal(t, []string{"PerconaServerMongoDB everest/mig-psmdb spec.image"}, noteFields(res.Changed))
	admit(t, res.Instance, in.Provider)
	rendersLive(t, in, res)
}

func TestConvertReportsPolicyDrift(t *testing.T) {
	t.Parallel()

	in := proxySQLPXC.input(t)
	set(in.LoadBalancerConfig.Object, "spec.annotations", map[string]any{
		"service.beta.kubernetes.io/aws-load-balancer-internal": "false",
		"service.beta.kubernetes.io/aws-load-balancer-type":     "nlb",
	})
	unstructured.RemoveNestedField(in.PodSchedulingPolicy.Object, "spec", "affinityConfig", "pxc", "proxy")
	res, err := Convert(in)
	require.NoError(t, err)

	want := []string{
		"DatabaseCluster team-a/pxc-sql spec.podSchedulingPolicyName",
		"DatabaseCluster team-a/pxc-sql spec.proxy.expose.loadBalancerConfigName",
		"LoadBalancerConfig internal-lb spec.annotations[service.beta.kubernetes.io/aws-load-balancer-internal]",
		"LoadBalancerConfig internal-lb spec.annotations[service.beta.kubernetes.io/aws-load-balancer-type]",
		"PodSchedulingPolicy zones-pxc spec.affinityConfig.pxc.proxy",
	}
	assert.Equal(t, want, noteFields(res.Changed))
	proxy := res.Instance.Spec.Components[componentProxy]
	assert.Equal(t, "true", proxy.Service.Annotations["service.beta.kubernetes.io/aws-load-balancer-internal"], "the Service's value")
	assert.NotNil(t, proxy.SchedulingPolicy, "the affinity the proxy runs with")
}

func TestConvertIsDeterministic(t *testing.T) {
	t.Parallel()

	for _, f := range []fixture{exportedPXC, exportedPSMDB, exportedPG, proxySQLPXC, shardedPSMDB, tunedPG} {
		first, err := Convert(f.input(t))
		require.NoError(t, err)
		want, err := json.Marshal(first)
		require.NoError(t, err)
		for range 5 {
			again, err := Convert(f.input(t))
			require.NoError(t, err)
			got, err := json.Marshal(again)
			require.NoError(t, err)
			assert.JSONEq(t, string(want), string(got), f.cr)
		}
	}
}

// TestPatroniParameters checks that every PostgreSQL parameter the cluster
// has comes back from the configuration as the provider parses it, with its
// type: Patroni restarts PostgreSQL for a parameter whose value changes.
func TestPatroniParameters(t *testing.T) {
	t.Parallel()

	parameters := map[string]any{
		"bool_on": "on", "bool_off": "off", "bool_yes": "yes", "bool_no": "no", "bool_y": "y", "bool_n": "n",
		"bool_true": "true", "bool_false": "FALSE", "null": "null", "tilde": "~", "empty": "",
		"int_string": "100", "negative_string": "-1", "float_string": "1.5", "hex": "0x1F", "octal": "0o17",
		"exponent": "1e3", "sexagesimal": "12:30", "date": "2001-12-14", "spaces": " leading and trailing ",
		"colon": "a: b", "hash": "#not a comment", "quotes": `'single' "double"`, "newline": "two\nlines",
		"unit": "128MB", "list": "pg_stat_statements,auto_explain",
		"int": float64(200), "float": 0.9, "zero": float64(0), "bool": true,
	}
	in := exportedPG.input(t)
	set(in.Database.Percona.Object.Object, "spec.patroni.dynamicConfiguration.postgresql.parameters", parameters)
	res, err := Convert(in)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(configurationOf(t, res.Instance.Spec.Components[componentEngine])), &got))
	assert.Equal(t, parameters, got)
}

func TestPrune(t *testing.T) {
	t.Parallel()

	in := exportedPXC.input(t)
	topology := in.Provider.Spec.Topologies[topologyCluster]
	component := oecorev1.ComponentSpec{
		Type:      pxcHAProxy,
		Replicas:  new(int32(2)),
		Resources: resources("1", "1G", "", ""),
		Storage:   &oecorev1.Storage{Size: resource.MustParse("1Gi")},
		SchedulingPolicy: &commonv1.SchedulingPolicy{
			NodeSelector: map[string]string{"disk": "ssd"},
			Tolerations:  []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpExists}},
		},
	}
	kept, removed, err := prune(component, topology.Components[componentProxy].SupportedFields.OpenAPIV3Schema)
	require.NoError(t, err)
	assert.Equal(t, []string{"schedulingPolicy.nodeSelector", "schedulingPolicy.tolerations"}, removed)
	want := component.DeepCopy()
	want.SchedulingPolicy = nil
	assert.Equal(t, *want, kept)
}

func TestConvertProxySQLStorage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		volume  map[string]any
		want    *oecorev1.Storage
		changed []string
	}{
		{
			// v1 gives the claim the engine's storage class, unless the
			// DatabaseCluster names another for the proxy.
			name: "a claim smaller than the provider's default, with its own storage class",
			volume: map[string]any{"persistentVolumeClaim": map[string]any{
				"resources":        map[string]any{"requests": map[string]any{"storage": "1Gi"}},
				"storageClassName": "slow",
			}},
			want: &oecorev1.Storage{Size: resource.MustParse("1Gi"), StorageClass: new("slow")},
		},
		{
			name:    "an emptyDir",
			volume:  map[string]any{"emptyDir": make(map[string]any)},
			changed: []string{"spec.proxysql.volumeSpec.emptyDir"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := proxySQLPXC.input(t)
			before, err := Convert(proxySQLPXC.input(t))
			require.NoError(t, err)
			setCR("spec.proxysql.volumeSpec", tt.volume)(t, &in)
			res, err := Convert(in)
			require.NoError(t, err)

			assert.Equal(t, tt.want, res.Instance.Spec.Components[componentProxy].Storage)
			assert.ElementsMatch(t, append(noteFields(before.Changed), qualified(in, tt.changed)...), noteFields(res.Changed))
			assert.Empty(t, res.Dropped)
			admit(t, res.Instance, in.Provider)
			rendersLive(t, in, res)
		})
	}
}

// TestRendersLiveChecksPostgreSQLLimits checks that the oracle still compares
// the PostgreSQL limits while it skips the requests the provider sets.
func TestRendersLiveChecksPostgreSQLLimits(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		component string
		field     string
	}{
		{componentEngine, "spec.instances[0].resources.limits"},
		{componentProxy, "spec.proxy.pgBouncer.resources.limits"},
	} {
		t.Run(tt.component, func(t *testing.T) {
			t.Parallel()
			in := tunedPG.input(t)
			res, err := Convert(in)
			require.NoError(t, err)
			differences, _ := renderedDifferences(t, in, res, pgAdoptionChanges...)
			require.Empty(t, differences)

			component := res.Instance.Spec.Components[tt.component]
			delete(component.Resources.Limits, corev1.ResourceMemory)
			res.Instance.Spec.Components[tt.component] = component
			differences, _ = renderedDifferences(t, in, res, pgAdoptionChanges...)
			require.Len(t, differences, 1)
			assert.Contains(t, differences[0], tt.field+":")
		})
	}
}

// setCR returns a mutation setting a field of the custom resource.
func setCR(path string, value any) func(t *testing.T, in *Input) {
	return func(t *testing.T, in *Input) {
		t.Helper()
		set(in.Database.Percona.Object.Object, path, value)
	}
}

func liveString(t *testing.T, in Input, path ...string) string {
	t.Helper()
	v, ok, err := unstructured.NestedString(in.Database.Percona.Object.Object, path...)
	require.NoError(t, err)
	require.True(t, ok)
	return v
}

// policyAffinity returns the affinity of a component in the fixture's
// PodSchedulingPolicy.
func policyAffinity(t *testing.T, in Input, engine, component string) *corev1.Affinity {
	t.Helper()
	affinity, err := decodeAffinity(object(in.PodSchedulingPolicy.Object, "spec", "affinityConfig", engine, component))
	require.NoError(t, err)
	require.NotNil(t, affinity)
	return affinity
}

func resources(cpuLimit, memoryLimit, cpuRequest, memoryRequest string) *corev1.ResourceRequirements {
	list := func(cpu, memory string) corev1.ResourceList {
		if cpu == "" {
			return nil
		}
		return corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}
	}
	return &corev1.ResourceRequirements{Limits: list(cpuLimit, memoryLimit), Requests: list(cpuRequest, memoryRequest)}
}

// noteFields returns the object and field of each note.
func noteFields(notes []Note) []string {
	if len(notes) == 0 {
		return nil
	}
	out := make([]string, 0, len(notes))
	for _, n := range notes {
		out = append(out, n.Object+" "+n.Field)
	}
	return out
}

// qualified returns fields of the fixture's custom resource as noteFields
// does.
func qualified(in Input, fields []string) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, objectRef(in.Database.Percona.Object.GetKind(), in.Database.Namespace, in.Database.Name)+" "+f)
	}
	return out
}

// TestResourceRuleErrors checks what the conversion says of resources the
// GA provider releases refuse on any component (providers.ResourceRulesAt),
// and that the release before each admits them. The release is set on the
// fixture's Provider: the rules are all the conversion reads of it.
func TestResourceRuleErrors(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		fixture fixture
		mutate  func(t *testing.T, in *Input)
		// before is the last release that enforces no resource rules, ga
		// the first that does.
		before, ga string
		err        []string
	}{
		{
			name:    "an engine with requests and no memory limit",
			fixture: exportedPG,
			mutate:  setCR("spec.instances[0].resources", map[string]any{"requests": map[string]any{"cpu": "1", "memory": "2G"}}),
			before:  "0.9.0", ga: "0.10.0",
			err: []string{
				"spec.instances[0].resources sets resources without a memory limit, and provider percona-postgresql 0.10.0 admits the engine's resources only with one: set a memory limit on the engine in v1 first",
			},
		},
		{
			name:    "a config server with a CPU limit only",
			fixture: shardedPSMDB,
			mutate:  setCR("spec.sharding.configsvrReplSet.resources", map[string]any{"limits": map[string]any{"cpu": "1"}}),
			before:  "0.7.3", ga: "0.8.0",
			err: []string{
				"spec.sharding.configsvrReplSet.resources sets resources without a memory limit, and provider percona-server-mongodb 0.8.0 admits the configServer's resources only with one",
			},
		},
		{
			name:    "a request above its limit",
			fixture: exportedPXC,
			mutate: setCR("spec.pxc.resources", map[string]any{
				"limits":   map[string]any{"cpu": "600m", "memory": "1G"},
				"requests": map[string]any{"cpu": "600m", "memory": "2G"},
			}),
			before: "0.6.3", ga: "0.7.0",
			err: []string{"spec.pxc.resources.requests.memory is above spec.pxc.resources.limits.memory, which provider percona-xtradb-cluster 0.7.0 refuses: lower the engine's request or raise its limit in v1 first"},
		},
		{
			name:    "a proxy with requests and no memory limit",
			fixture: exportedPG,
			mutate:  setCR("spec.proxy.pgBouncer.resources", map[string]any{"requests": map[string]any{"memory": "128Mi"}}),
			before:  "0.9.0", ga: "0.10.0",
		},
		{
			name:    "no limits",
			fixture: shardedPSMDB,
			mutate:  setCR("spec.sharding.mongos.resources", nil),
			before:  "0.7.3", ga: "0.8.0",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			convert := func(version string) error {
				in := tt.fixture.input(t)
				tt.mutate(t, &in)
				in.Provider.Spec.Release.Version = version
				_, err := Convert(in)
				return err
			}
			require.NoError(t, convert(tt.before), "%s enforces no resource rules", tt.before)

			err := convert(tt.ga)
			if len(tt.err) == 0 {
				assert.NoError(t, err)
				return
			}
			for _, want := range tt.err {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}
