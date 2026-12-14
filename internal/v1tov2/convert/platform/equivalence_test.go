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

package platform

import (
	"encoding/csv"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// v1Enforcer returns v1's enforcer for policy: Casbin, with v1's model,
// which testdata/v1-model.conf copies from data/rbac/model.conf on the
// v1.x branch, the policy loaded line by line as v1's adapters load it
// (pkg/rbac/utils.LoadPolicyLine), and the rules v1 adds for role:admin.
func v1Enforcer(t *testing.T, policy string) *casbin.Enforcer {
	t.Helper()
	b, err := os.ReadFile("testdata/v1-model.conf")
	require.NoError(t, err)
	m, err := model.NewModelFromString(string(b))
	require.NoError(t, err)
	for line := range strings.SplitSeq(policy, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := csv.NewReader(strings.NewReader(line))
		r.Comment = '#'
		r.TrimLeadingSpace = true
		tokens, err := r.Read()
		require.NoError(t, err)
		require.NoError(t, persist.LoadPolicyArray(tokens, m))
	}
	e, err := casbin.NewEnforcer(m)
	require.NoError(t, err)
	for _, r := range v1Resources() {
		object := "*"
		if r.namespaced {
			object = "*/*"
		}
		_, err := e.AddPolicy(common.EverestAdminRole, r.name, rbac.ActionAll, object)
		require.NoError(t, err)
	}
	require.NoError(t, e.BuildRoleLinks())
	return e
}

// v2Authorizer returns v2's authorizer for policy, loaded from the RBAC
// ConfigMap as v2's server loads it.
func v2Authorizer(t *testing.T, policy string) *rbac.PolicyAuthorizer {
	t.Helper()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: common.EverestRBACConfigMapName, Namespace: "everest-system"},
		Data:       map[string]string{EnabledKey: "true", PolicyKey: policy},
	}
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), cm.Namespace).WithKubernetesClient(fake.NewClientBuilder().WithObjects(cm).Build())
	a, err := rbac.NewAuthorizer(t.Context(), k, zap.NewNop().Sugar())
	require.NoError(t, err)
	return a
}

// subjects returns the users and groups policy names, and one it doesn't.
func subjects(policy string) []string {
	out := []string{"nobody"}
	for line := range strings.SplitSeq(policy, "\n") {
		values := strings.Split(line, ",")
		if len(values) < 3 { //nolint:mnd // p or g, and two values at least
			continue
		}
		subject := strings.TrimSpace(values[1])
		switch strings.TrimSpace(values[0]) {
		case "p", "g":
			if !strings.HasPrefix(subject, common.EverestRBACRolePrefix) && !slices.Contains(out, subject) {
				out = append(out, subject)
			}
		}
	}
	return out
}

// TestTranslatedPolicyAllowsWhatV1Allowed checks, for every subject of each
// test policy, that v2's authorizer answers each request as v1's enforcer
// answers the v1 request it corresponds to; that the grants added for v2
// are held by exactly the subjects v1 allowed what they are for; and that
// the resources v2 added are left to role:admin.
func TestTranslatedPolicyAllowsWhatV1Allowed(t *testing.T) {
	t.Parallel()
	namespaces := []string{"dev", "prod", "team-a", "namespace-a", "a2", "alice", "everest"}
	names := []string{"orders", "database-a", "s3-backups", "pmm", "shared", "x-db-y"}
	// pairs are the v1 resources with a v2 equivalent of the same objects.
	pairs := map[string]string{
		v1DatabaseClusters:        rbac.ResourceInstances,
		v1DatabaseClusterBackups:  rbac.ResourceBackups,
		v1DatabaseClusterRestores: rbac.ResourceRestores,
		v1BackupStorages:          rbac.ResourceBackupStorages,
		v1MonitoringInstances:     rbac.ResourceMonitoringDestinations,
	}
	// lossy are the subjects whose rules v2 can't express, which the
	// translation keeps as comments: v2 allows them less than v1 did.
	lossy := []string{"ivan"}

	for name, policy := range testPolicies(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := translatePolicy(policy, testProviders())
			require.NoError(t, err)
			v1 := v1Enforcer(t, policy)
			v2 := v2Authorizer(t, got.text)

			for _, subject := range subjects(policy) {
				v1Allows := func(resource, action, object string) bool {
					ok, err := v1.Enforce(subject, resource, action, object)
					require.NoError(t, err)
					return ok
				}
				v2Allows := func(resource, action, object string) bool {
					d, err := v2.Decide(t.Context(), rbac.User{Subject: subject, Kind: rbac.PrincipalUser}, rbac.Request{Resource: resource, Action: action, Object: object})
					require.NoError(t, err)
					return d.Allowed
				}
				same := func(want bool, resource, action, object string) {
					t.Helper()
					got := v2Allows(resource, action, object)
					if slices.Contains(lossy, subject) {
						assert.False(t, got && !want, "%s: v2 allows %s %s %s, which v1 didn't", subject, resource, action, object)
						return
					}
					assert.Equal(t, want, got, "%s: %s %s %s", subject, resource, action, object)
				}
				anyV1 := func(resources, actions []string) bool {
					for _, ns := range namespaces {
						for _, n := range names {
							for _, r := range resources {
								for _, a := range actions {
									if v1Allows(r, a, ns+"/"+n) {
										return true
									}
								}
							}
						}
					}
					return false
				}
				writes := []string{rbac.ActionCreate, rbac.ActionUpdate}

				for _, ns := range namespaces {
					for _, action := range v1Actions() {
						same(v1Allows(v1Namespaces, action, ns), rbac.ResourceNamespaces, action, localCluster+"/"+ns)
					}
					for _, n := range names {
						object := ns + "/" + n
						v2Object := localCluster + "/" + object
						for v1Resource, v2Resource := range pairs {
							for _, action := range v1Actions() {
								same(v1Allows(v1Resource, action, object), v2Resource, action, v2Object)
							}
						}
						same(v1Allows(v1DatabaseClusterCreds, rbac.ActionRead, object), rbac.ResourceInstances, rbac.ActionReadConnection, v2Object)

						storage := func(actions ...string) bool {
							for _, a := range actions {
								if v1Allows(v1BackupStorages, a, object) || v1Allows(v1MonitoringInstances, a, object) {
									return true
								}
							}
							return false
						}
						same(storage(rbac.ActionCreate), rbac.ResourceSecrets, rbac.ActionCreate, v2Object)
						same(storage(writes...), rbac.ResourceSecrets, rbac.ActionRead, v2Object)
						same(storage(writes...), rbac.ResourceSecrets, rbac.ActionUse, v2Object)
						same(storage(rbac.ActionUpdate), rbac.ResourceSecrets, rbac.ActionUpdate, v2Object)
						same(storage(rbac.ActionDelete), rbac.ResourceSecrets, rbac.ActionDelete, v2Object)
					}
				}

				for engine, provider := range testProviders() {
					for _, action := range v1Actions() {
						inAny := false
						for _, ns := range namespaces {
							inAny = inAny || v1Allows(v1DatabaseEngines, action, ns+"/"+engine.OperatorName())
						}
						same(inAny, rbac.ResourceProviders, action, localCluster+"/"+provider)
					}
				}

				same(anyV1([]string{v1DatabaseClusters}, writes), rbac.ResourceStorageClasses, rbac.ActionRead, localCluster+"/standard")
				same(anyV1([]string{v1DatabaseClusters}, writes) || anyV1([]string{v1DatabaseClusterBackups}, []string{rbac.ActionCreate}),
					rbac.ResourceBackupClasses, rbac.ActionRead, localCluster+"/percona-xtradb-cluster",
				)
				same(anyV1([]string{v1BackupStorages}, writes), rbac.ResourceBackupStorageClasses, rbac.ActionRead, localCluster+"/s3")
				same(anyV1([]string{v1MonitoringInstances}, writes), rbac.ResourceMonitoringClasses, rbac.ActionRead, localCluster+"/pmm")

				roles, err := v1.GetImplicitRolesForUser(subject)
				require.NoError(t, err)
				admin := slices.Contains(roles, common.EverestAdminRole)
				for _, r := range []rbac.Request{
					{Resource: rbac.ResourceConfigMaps, Action: rbac.ActionRead, Object: localCluster + "/dev/orders"},
					{Resource: rbac.ResourceInstancePresets, Action: rbac.ActionRead, Object: localCluster + "/dev/small"},
					{Resource: rbac.ResourceClusterInstancePresets, Action: rbac.ActionRead, Object: localCluster + "/small"},
					{Resource: rbac.ResourcePlugins, Action: rbac.ActionCreate, Object: localCluster + "/audit"},
					{Resource: rbac.ResourceInstalledExtensions, Action: rbac.ActionRead, Object: localCluster + "/audit"},
					{Resource: rbac.ResourceBackupImports, Action: rbac.ActionCreate, Object: localCluster + "/dev/import"},
					{Resource: rbac.ResourceClusters, Action: rbac.ActionRead, Object: localCluster},
					{Resource: rbac.ResourcePlatformEvents, Action: rbac.ActionRead, Object: "*"},
				} {
					same(admin, r.Resource, r.Action, r.Object)
				}
			}
		})
	}
}
