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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
)

// TestConvertKeepsOperatorAntiAffinity converts clusters that run with the
// Percona operators' anti-affinity, which v1 leaves to them without a
// PodSchedulingPolicy, for the provider releases before and from the one
// that gives a component without a schedulingPolicy a preferred
// anti-affinity instead (providers.SchedulingAt). Before, the Instance
// leaves it unset, as it always did; from it, it writes the operator's
// anti-affinity out, and rendersLive checks the pods get the affinity they
// run with.
func TestConvertKeepsOperatorAntiAffinity(t *testing.T) {
	t.Parallel()

	pxc := func(component string) map[string]string { return pxcLabels("mig-pxc", component) }
	tests := []struct {
		name    string
		fixture fixture
		release string
		cr      map[string]any
		// want are the schedulingPolicy of the components.
		want    map[string]*commonv1.SchedulingPolicy
		changed []string
		skip    []string
	}{
		{
			name:    "PXC before 0.7.0",
			fixture: exportedPXC,
			release: "0.6.3",
			want:    map[string]*commonv1.SchedulingPolicy{componentEngine: nil, componentProxy: nil},
			changed: []string{"PerconaXtraDBCluster everest/mig-pxc spec.haproxy.affinity.antiAffinityTopologyKey"},
			skip:    []string{"haproxy.affinity"},
		},
		{
			name:    "PXC 0.7.0",
			fixture: exportedPXC,
			release: "0.7.0",
			want: map[string]*commonv1.SchedulingPolicy{
				componentEngine: requiredAntiAffinity(corev1.LabelHostname, pxc("pxc")),
				componentProxy:  requiredAntiAffinity(corev1.LabelHostname, pxc(pxcHAProxy)),
			},
		},
		{
			name:    "PXC 0.7.0 with the operator's other keys",
			fixture: exportedPXC,
			release: "0.7.0",
			cr: map[string]any{
				"spec.pxc.affinity":     map[string]any{"antiAffinityTopologyKey": corev1.LabelTopologyZone},
				"spec.haproxy.affinity": map[string]any{"antiAffinityTopologyKey": affinityOff},
			},
			want: map[string]*commonv1.SchedulingPolicy{
				componentEngine: requiredAntiAffinity(corev1.LabelTopologyZone, pxc("pxc")),
				componentProxy:  {},
			},
		},
		{
			name:    "PXC 0.7.0 with a key the operator doesn't take",
			fixture: exportedPXC,
			release: "0.7.0",
			cr:      map[string]any{"spec.pxc.affinity": map[string]any{"antiAffinityTopologyKey": "example.com/rack"}},
			want: map[string]*commonv1.SchedulingPolicy{
				componentEngine: requiredAntiAffinity(corev1.LabelHostname, pxc("pxc")),
				componentProxy:  requiredAntiAffinity(corev1.LabelHostname, pxc(pxcHAProxy)),
			},
		},
		{
			name:    "PXC 0.7.0 with ProxySQL and a scheduling policy for the engine only",
			fixture: proxySQLPXC,
			release: "0.7.0",
			cr:      map[string]any{"spec.proxysql.affinity": nil},
			want: map[string]*commonv1.SchedulingPolicy{
				componentProxy: requiredAntiAffinity(corev1.LabelHostname, pxcLabels("pxc-sql", pxcProxySQL)),
			},
			changed: []string{
				"DatabaseCluster team-a/pxc-sql spec.podSchedulingPolicyName",
				"DatabaseCluster team-a/pxc-sql spec.proxy.expose.loadBalancerConfigName",
				"PodSchedulingPolicy zones-pxc spec.affinityConfig.pxc.proxy",
			},
		},
		{
			name:    "MongoDB before 0.8.0",
			fixture: exportedPSMDB,
			release: "0.7.3",
			want:    map[string]*commonv1.SchedulingPolicy{componentEngine: nil},
		},
		{
			name:    "MongoDB 0.8.0",
			fixture: exportedPSMDB,
			release: "0.8.0",
			want:    map[string]*commonv1.SchedulingPolicy{componentEngine: requiredAntiAffinity(corev1.LabelHostname, nil)},
		},
		{
			name:    "sharded MongoDB before 0.8.0",
			fixture: shardedPSMDB,
			release: "0.7.3",
			cr:      map[string]any{"spec.replsets[0].affinity": nil, "spec.replsets[1].affinity": nil, "spec.sharding.configsvrReplSet.affinity": nil},
			want: map[string]*commonv1.SchedulingPolicy{
				componentEngine: nil, componentConfigServer: nil, componentProxy: nil,
			},
			changed: []string{
				"DatabaseCluster team-b/mongo-shard spec.proxy.expose.loadBalancerConfigName",
				"PerconaServerMongoDB team-b/mongo-shard spec.sharding.configsvrReplSet.configuration",
				"PerconaServerMongoDB team-b/mongo-shard spec.sharding.mongos.affinity.antiAffinityTopologyKey",
				"PodSchedulingPolicy zones-psmdb spec.affinityConfig.psmdb.configServer",
				"PodSchedulingPolicy zones-psmdb spec.affinityConfig.psmdb.engine",
			},
			skip: []string{"sharding.configsvrReplSet.configuration", "sharding.mongos.affinity"},
		},
		{
			name:    "sharded MongoDB 0.8.0",
			fixture: shardedPSMDB,
			release: "0.8.0",
			cr: map[string]any{
				"spec.replsets[0].affinity": nil, "spec.replsets[1].affinity": nil,
				"spec.sharding.configsvrReplSet.affinity": nil,
				"spec.sharding.mongos.affinity":           map[string]any{"antiAffinityTopologyKey": affinityOff},
			},
			want: map[string]*commonv1.SchedulingPolicy{
				// One term for both shards, which the provider gives each
				// shard's own pods.
				componentEngine:       requiredAntiAffinity(corev1.LabelHostname, nil),
				componentConfigServer: requiredAntiAffinity(corev1.LabelHostname, nil),
				componentProxy:        {},
			},
			changed: []string{
				"DatabaseCluster team-b/mongo-shard spec.proxy.expose.loadBalancerConfigName",
				"PerconaServerMongoDB team-b/mongo-shard spec.sharding.configsvrReplSet.configuration",
				"PodSchedulingPolicy zones-psmdb spec.affinityConfig.psmdb.configServer",
				"PodSchedulingPolicy zones-psmdb spec.affinityConfig.psmdb.engine",
			},
			skip: []string{"sharding.configsvrReplSet.configuration"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := tt.fixture.input(t)
			in.Provider.Spec.Release.Version = tt.release
			for path, value := range tt.cr {
				set(in.Database.Percona.Object.Object, path, value)
			}
			res, err := Convert(in)
			require.NoError(t, err)

			for component, want := range tt.want {
				assert.Equal(t, want, res.Instance.Spec.Components[component].SchedulingPolicy, "components[%s].schedulingPolicy", component)
			}
			assert.Equal(t, tt.changed, noteFields(res.Changed), "changed")
			assert.Empty(t, res.Dropped, "dropped")
			admit(t, res.Instance, in.Provider)
			rendersLive(t, in, res, tt.skip...)
		})
	}
}

// TestConvertReportsFilledSelectors converts a cluster on v1's default
// PodSchedulingPolicy for MongoDB, whose term selects no pods, which MongoDB
// 0.8.0 makes select the component's: the pods' affinity changes, which the
// conversion reports.
func TestConvertReportsFilledSelectors(t *testing.T) {
	t.Parallel()

	v1Default := map[string]any{"podAntiAffinity": map[string]any{
		"preferredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{
			"weight":          int64(1),
			"podAffinityTerm": map[string]any{"topologyKey": corev1.LabelHostname},
		}},
	}}
	for release, changed := range map[string]bool{"0.7.3": false, "0.8.0": true} {
		t.Run(release, func(t *testing.T) {
			t.Parallel()
			in := exportedPSMDB.input(t)
			in.Provider.Spec.Release.Version = release
			set(in.Database.Percona.Object.Object, "spec.replsets[0].affinity", map[string]any{"advanced": v1Default})
			res, err := Convert(in)
			require.NoError(t, err)

			field := qualified(in, []string{"spec.replsets[0].affinity.advanced"})[0]
			differences, _ := renderedDifferences(t, in, res)
			if !changed {
				assert.NotContains(t, noteFields(res.Changed), field)
				assert.Empty(t, differences)
				return
			}
			assert.Contains(t, noteFields(res.Changed), field)
			assert.Len(t, differences, 1, "the term selects the engine's pods")
			rendersLive(t, in, res, "replsets[0].affinity")
		})
	}
}

// requiredAntiAffinity is the scheduling policy of the operators'
// anti-affinity on key, among the pods podLabels select, or among the pods
// the provider fills in when podLabels is nil.
func requiredAntiAffinity(key string, podLabels map[string]string) *commonv1.SchedulingPolicy {
	term := corev1.PodAffinityTerm{TopologyKey: key}
	if podLabels != nil {
		term.LabelSelector = &metav1.LabelSelector{MatchLabels: podLabels}
	}
	return &commonv1.SchedulingPolicy{Affinity: &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{term}},
	}}
}
