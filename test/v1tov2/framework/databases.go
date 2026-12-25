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

package framework

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// ProxyMongos is the proxy type of MongoDB databases, sharded or not: v1
// exposes a replica set through it too.
const ProxyMongos = "mongos"

// Engine is a v1 engine type.
type Engine string

// The v1 engines.
const (
	PXC        Engine = "pxc"
	PSMDB      Engine = "psmdb"
	PostgreSQL Engine = "postgresql"
)

// Database is a v1 DatabaseCluster of the installation, with what the
// suite needs to reach it.
type Database struct {
	Namespace string
	Name      string
	Engine    Engine
	// Version is the engine version, spec.engine.version.
	Version string
	// Proxy is the proxy type: haproxy, proxysql, pgbouncer or mongos.
	Proxy string
	// Sharded makes a MongoDB database sharded, with one shard.
	Sharded bool
	// Expose is how the proxy is exposed: ClusterIP or LoadBalancer.
	Expose string
	// LoadBalancerConfig is the LoadBalancerConfig of the proxy, when
	// Expose is LoadBalancer.
	LoadBalancerConfig string
	// UserSecretsName is a users Secret the user made before creating the
	// database. Empty for the one v1 generates, everest-secrets-<name>.
	UserSecretsName string
	// PodSchedulingPolicy is the PodSchedulingPolicy of the database.
	PodSchedulingPolicy string
	// MonitoringConfig is the MonitoringConfig the database is monitored
	// with.
	MonitoringConfig string
	// BackupStorage is the BackupStorage of the backup schedule, of PITR
	// and of the on-demand backup. No backups when empty.
	BackupStorage string
	// PITR turns on point-in-time recovery.
	PITR bool

	// bypass is the Service the workload reaches the database through
	// instead of its proxy, when the proxy turned the client away at setup
	// (Workload.checkProxy). Empty goes through the proxy.
	bypass string
}

// Key returns namespace/name.
func (d *Database) Key() string {
	return d.Namespace + "/" + d.Name
}

// Restored returns the database name restored from a backup of d: d's
// engine and proxy, its own users Secret, reached through its own proxy.
func (d *Database) Restored(name string) *Database {
	r := *d
	r.Name, r.UserSecretsName, r.Expose = name, "", "ClusterIP"
	if d.bypass != "" {
		r.bypass = name + "-pxc"
	}
	return &r
}

// UsersSecret returns the name of the Secret with the database's users.
func (d *Database) UsersSecret() string {
	if d.UserSecretsName != "" {
		return d.UserSecretsName
	}
	return "everest-secrets-" + d.Name
}

// UpstreamGVK returns the kind of the Percona custom resource.
func (d *Database) UpstreamGVK() schema.GroupVersionKind {
	switch d.Engine {
	case PXC:
		return PXCGVK
	case PSMDB:
		return PSMDBGVK
	case PostgreSQL:
		return PGGVK
	}
	return schema.GroupVersionKind{}
}

// ScheduleName returns the name of the database's backup schedule. v1
// requires schedule names to be unique in a namespace.
func (d *Database) ScheduleName() string {
	return d.Name + "-daily"
}

// Manifest returns the DatabaseCluster, as YAML.
func (d *Database) Manifest() (string, error) {
	out, err := yaml.Marshal(d.Object())
	if err != nil {
		return "", fmt.Errorf("encode DatabaseCluster %s: %w", d.Key(), err)
	}
	return string(out), nil
}

// Object returns the DatabaseCluster, as v1's UI posts it to v1's API.
//
//nolint:goconst,funlen // a manifest, whose keys are v1's API.
func (d *Database) Object() map[string]any {
	engine := map[string]any{
		"type":     string(d.Engine),
		"version":  d.Version,
		"replicas": 1,
		// The v2 PSMDB provider admits no less than 600m and 512Mi.
		"resources": map[string]any{"cpu": "600m", "memory": "1G"},
		"storage":   map[string]any{"size": "2Gi"},
	}
	if d.UserSecretsName != "" {
		engine["userSecretsName"] = d.UserSecretsName
	}
	expose := map[string]any{"type": d.Expose}
	if d.Expose == "" {
		expose["type"] = "ClusterIP"
	}
	if d.LoadBalancerConfig != "" {
		expose["loadBalancerConfigName"] = d.LoadBalancerConfig
	}
	proxy := map[string]any{
		"type":     d.Proxy,
		"replicas": 1,
		"expose":   expose,
	}
	if d.Proxy != ProxyMongos || d.Sharded {
		proxy["resources"] = map[string]any{"cpu": "200m", "memory": "256M"}
	}
	spec := map[string]any{"engine": engine, "proxy": proxy}
	if d.Sharded {
		spec["sharding"] = map[string]any{
			"enabled":      true,
			"shards":       1,
			"configServer": map[string]any{"replicas": 1},
		}
	}
	if d.PodSchedulingPolicy != "" {
		spec["podSchedulingPolicyName"] = d.PodSchedulingPolicy
	}
	if d.MonitoringConfig != "" {
		spec["monitoring"] = map[string]any{
			"monitoringConfigName": d.MonitoringConfig,
			"resources": map[string]any{
				"requests": map[string]any{"cpu": "50m", "memory": "64Mi"},
			},
		}
	}
	if d.BackupStorage != "" {
		backup := map[string]any{
			"schedules": []any{map[string]any{
				"name":              d.ScheduleName(),
				"enabled":           true,
				"backupStorageName": d.BackupStorage,
				// Once a year, so that no scheduled backup runs during
				// the suite: one in progress blocks the upgrade.
				"schedule":        "0 0 1 1 *",
				"retentionCopies": 3,
			}},
		}
		if d.PITR {
			// v1 requires a storage for PXC only, and its UI sets none
			// for the others: they use the schedules' storage.
			pitr := map[string]any{"enabled": true}
			if d.Engine == PXC {
				pitr["backupStorageName"] = d.BackupStorage
			}
			backup["pitr"] = pitr
		}
		spec["backup"] = backup
	}
	return map[string]any{
		"apiVersion": DatabaseClusterGVK.GroupVersion().String(),
		"kind":       DatabaseClusterGVK.Kind,
		"metadata":   map[string]any{"name": d.Name, "namespace": d.Namespace},
		"spec":       spec,
	}
}
