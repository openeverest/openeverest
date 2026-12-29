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

package inventory

import (
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/openeverest/openeverest/v2/internal/gitops"
)

// statusReady is the status.status of a ready DatabaseCluster.
const statusReady = "ready"

// Database is a v1 DatabaseCluster, and the Percona custom resource of the
// same name v1 rendered it into.
type Database struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Engine is spec.engine.type. It may be an engine the tool doesn't know.
	Engine Engine `json:"engine"`
	// EngineVersion is the engine build, spec.engine.version, e.g. 8.4.8-8.1.
	EngineVersion string `json:"engineVersion"`
	// CRVersion is the spec.crVersion of the Percona custom resource: the
	// operator version whose API the cluster is on. When the custom resource
	// is missing, it is the DatabaseCluster's status.crVersion.
	CRVersion string `json:"crVersion,omitempty"`
	// Paused is spec.paused.
	Paused bool `json:"paused"`
	// Status is status.status: ready, initializing, paused, error...
	Status string `json:"status"`
	// Replicas, Resources and Storage are the engine's.
	Replicas  int32     `json:"replicas"`
	Resources Resources `json:"resources"`
	Storage   Storage   `json:"storage"`
	// UserSecretsName is the Secret with the database's credentials.
	UserSecretsName string `json:"userSecretsName,omitempty"`
	Proxy           Proxy  `json:"proxy"`
	// Sharding is nil unless the cluster is sharded, which only PSMDB can be.
	Sharding *Sharding `json:"sharding,omitempty"`
	Backup   Backup    `json:"backup"`
	// MonitoringConfigName is the v1 MonitoringConfig that monitors the
	// database, if any.
	MonitoringConfigName string `json:"monitoringConfigName,omitempty"`
	// PMM is how v1 set up the PMM client of a monitored database, nil if
	// the database isn't monitored or its Percona custom resource is missing.
	PMM *PMMClient `json:"pmm,omitempty"`
	// SplitHorizonDNSConfigName is the v1 SplitHorizonDNSConfig of the
	// database, if any: spec.engineFeatures.psmdb.splitHorizonDnsConfigName.
	SplitHorizonDNSConfigName string `json:"splitHorizonDnsConfigName,omitempty"`
	// PodSchedulingPolicyName is the v1 PodSchedulingPolicy of the database,
	// if any.
	PodSchedulingPolicyName string `json:"podSchedulingPolicyName,omitempty"`
	// Percona is the Percona custom resource, nil when it is missing.
	Percona *PerconaCluster `json:"percona,omitempty"`
	// GitOps is the GitOps controller that applies the DatabaseCluster, if
	// its metadata shows one.
	GitOps *gitops.Controller `json:"gitOps,omitempty"`
	// Object is the DatabaseCluster as read.
	Object *unstructured.Unstructured `json:"-"`
}

// PerconaCluster is the Percona custom resource of a database.
type PerconaCluster struct {
	// Kind is PerconaXtraDBCluster, PerconaServerMongoDB or PerconaPGCluster.
	Kind string `json:"kind"`
	// State is status.state: ready, initializing, paused, error...
	State string `json:"state"`
	// Object is the custom resource as read.
	Object *unstructured.Unstructured `json:"-"`
}

// Resources are the CPU and memory of each replica of a component.
type Resources struct {
	// Limits are resources.limits or, when it is unset, the deprecated
	// resources.cpu and resources.memory, which v1 applies as limits.
	Limits ResourceValues `json:"limits"`
	// Requests are resources.requests, nil when unset: v1 then sets the
	// requests of each engine its own way.
	Requests *ResourceValues `json:"requests,omitempty"`
}

// ResourceValues are amounts of CPU and memory. Zero means unset.
type ResourceValues struct {
	CPU    resource.Quantity `json:"cpu"`
	Memory resource.Quantity `json:"memory"`
}

// Storage is the volume of each replica of the engine.
type Storage struct {
	Size resource.Quantity `json:"size"`
	// Class is the StorageClass, "" for the cluster's default.
	Class string `json:"class,omitempty"`
}

// Proxy is the proxy, router or connection pooler in front of the engine.
type Proxy struct {
	// Type is haproxy, proxysql, pgbouncer or mongos.
	Type string `json:"type,omitempty"`
	// Replicas is nil when v1 chooses the number.
	Replicas  *int32    `json:"replicas,omitempty"`
	Resources Resources `json:"resources"`
	// ExposeType is spec.proxy.expose.type: ClusterIP, LoadBalancer,
	// NodePort, or the deprecated internal or external.
	ExposeType string `json:"exposeType,omitempty"`
	// LoadBalancerConfigName is the v1 LoadBalancerConfig of the proxy's
	// Service, if any.
	LoadBalancerConfigName string `json:"loadBalancerConfigName,omitempty"`
}

// Sharding is the sharding of a PSMDB cluster.
type Sharding struct {
	Shards               int32 `json:"shards"`
	ConfigServerReplicas int32 `json:"configServerReplicas"`
}

// Backup is the backup configuration of a database.
type Backup struct {
	Schedules []BackupSchedule `json:"schedules,omitempty"`
	PITR      PITR             `json:"pitr"`
}

// BackupSchedule is a scheduled backup.
type BackupSchedule struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Schedule string `json:"schedule"`
	// RetentionCopies is how many backups to keep, 0 for all.
	RetentionCopies   int32  `json:"retentionCopies,omitempty"`
	BackupStorageName string `json:"backupStorageName"`
}

// PITR is point-in-time recovery.
type PITR struct {
	Enabled           bool   `json:"enabled"`
	BackupStorageName string `json:"backupStorageName,omitempty"`
	UploadIntervalSec int    `json:"uploadIntervalSec,omitempty"`
}

// BackupTargets returns the storages a backup of the database is taken to
// when it names none, in order of preference: the storage of its first
// enabled schedule, of its point-in-time recovery, and the only storage
// of its namespace, namespaceStorages. A storage its latest backup is kept
// in comes before the last.
func (d *Database) BackupTargets(namespaceStorages []string) []string {
	var out []string
	for _, s := range d.Backup.Schedules {
		if s.Enabled && s.BackupStorageName != "" {
			out = append(out, s.BackupStorageName)
			break
		}
	}
	if d.Backup.PITR.Enabled && d.Backup.PITR.BackupStorageName != "" {
		out = append(out, d.Backup.PITR.BackupStorageName)
	}
	if len(namespaceStorages) == 1 {
		out = append(out, namespaceStorages[0])
	}
	return out
}

// Key returns the database's namespace/name.
func (d *Database) Key() string {
	return d.Namespace + "/" + d.Name
}

// Ready reports whether v1 reports the database as ready.
func (d *Database) Ready() bool {
	return d.Status == statusReady
}

// BackupStorageNames returns the v1 BackupStorages the database's backup
// schedules use, and its PITR when PITR is enabled, sorted. v1 keeps the
// PITR storage when PITR is disabled, and nothing uses it then.
func (d *Database) BackupStorageNames() []string {
	names := make([]string, 0, len(d.Backup.Schedules)+1)
	for _, s := range d.Backup.Schedules {
		names = append(names, s.BackupStorageName)
	}
	if d.Backup.PITR.Enabled {
		names = append(names, d.Backup.PITR.BackupStorageName)
	}
	slices.Sort(names)
	return slices.DeleteFunc(slices.Compact(names), func(n string) bool { return n == "" })
}

// v1DatabaseCluster is the part of v1's DatabaseCluster the tool reads.
type v1DatabaseCluster struct {
	Spec struct {
		Paused bool `json:"paused"`
		Engine struct {
			Type            string      `json:"type"`
			Version         string      `json:"version"`
			Replicas        int32       `json:"replicas"`
			Storage         Storage     `json:"storage"`
			Resources       v1Resources `json:"resources"`
			UserSecretsName string      `json:"userSecretsName"`
		} `json:"engine"`
		Proxy struct {
			Type     string `json:"type"`
			Replicas *int32 `json:"replicas"`
			Expose   struct {
				Type                   string `json:"type"`
				LoadBalancerConfigName string `json:"loadBalancerConfigName"`
			} `json:"expose"`
			Resources v1Resources `json:"resources"`
		} `json:"proxy"`
		Backup     Backup `json:"backup"`
		Monitoring *struct {
			MonitoringConfigName string `json:"monitoringConfigName"`
		} `json:"monitoring"`
		Sharding *struct {
			Enabled      bool  `json:"enabled"`
			Shards       int32 `json:"shards"`
			ConfigServer struct {
				Replicas int32 `json:"replicas"`
			} `json:"configServer"`
		} `json:"sharding"`
		PodSchedulingPolicyName string `json:"podSchedulingPolicyName"`
		EngineFeatures          *struct {
			PSMDB *struct {
				SplitHorizonDNSConfigName string `json:"splitHorizonDnsConfigName"`
			} `json:"psmdb"`
		} `json:"engineFeatures"`
	} `json:"spec"`
	Status struct {
		Status    string `json:"status"`
		CRVersion string `json:"crVersion"`
	} `json:"status"`
}

type v1Resources struct {
	CPU      resource.Quantity `json:"cpu"`
	Memory   resource.Quantity `json:"memory"`
	Limits   *ResourceValues   `json:"limits"`
	Requests *ResourceValues   `json:"requests"`
}

func (r v1Resources) resources() Resources {
	out := Resources{Limits: ResourceValues{CPU: r.CPU, Memory: r.Memory}, Requests: r.Requests}
	if r.Limits != nil {
		out.Limits = *r.Limits
	}
	return out
}

// newDatabase reads the DatabaseCluster dc. The Percona custom resource is
// left to the caller.
func newDatabase(dc *unstructured.Unstructured) (Database, error) {
	var v1 v1DatabaseCluster
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(dc.Object, &v1); err != nil {
		return Database{}, fmt.Errorf("decode DatabaseCluster %s/%s: %w", dc.GetNamespace(), dc.GetName(), err)
	}
	spec := v1.Spec
	db := Database{
		Namespace:       dc.GetNamespace(),
		Name:            dc.GetName(),
		Engine:          Engine(spec.Engine.Type),
		EngineVersion:   spec.Engine.Version,
		CRVersion:       v1.Status.CRVersion,
		Paused:          spec.Paused,
		Status:          v1.Status.Status,
		Replicas:        spec.Engine.Replicas,
		Resources:       spec.Engine.Resources.resources(),
		Storage:         spec.Engine.Storage,
		UserSecretsName: spec.Engine.UserSecretsName,
		Proxy: Proxy{
			Type:                   spec.Proxy.Type,
			Replicas:               spec.Proxy.Replicas,
			Resources:              spec.Proxy.Resources.resources(),
			ExposeType:             spec.Proxy.Expose.Type,
			LoadBalancerConfigName: spec.Proxy.Expose.LoadBalancerConfigName,
		},
		Backup:                  spec.Backup,
		PodSchedulingPolicyName: spec.PodSchedulingPolicyName,
		GitOps:                  gitops.Of(dc),
		Object:                  dc,
	}
	if s := spec.Sharding; s != nil && s.Enabled {
		db.Sharding = &Sharding{Shards: s.Shards, ConfigServerReplicas: s.ConfigServer.Replicas}
	}
	if spec.Monitoring != nil {
		db.MonitoringConfigName = spec.Monitoring.MonitoringConfigName
	}
	if f := spec.EngineFeatures; f != nil && f.PSMDB != nil {
		db.SplitHorizonDNSConfigName = f.PSMDB.SplitHorizonDNSConfigName
	}
	return db, nil
}

// setPercona records the Percona custom resource of db.
func (d *Database) setPercona(cr *unstructured.Unstructured) {
	state, _, _ := unstructured.NestedString(cr.Object, "status", "state")
	d.Percona = &PerconaCluster{Kind: cr.GetKind(), State: state, Object: cr}
	if v, _, _ := unstructured.NestedString(cr.Object, "spec", "crVersion"); v != "" {
		d.CRVersion = v
	}
}
