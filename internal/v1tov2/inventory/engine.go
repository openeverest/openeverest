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

import "k8s.io/apimachinery/pkg/runtime/schema"

// Engine is a database engine of v1: the spec.engine.type of a
// DatabaseCluster.
type Engine string

const (
	// EnginePXC is Percona XtraDB Cluster.
	EnginePXC Engine = "pxc"
	// EnginePSMDB is Percona Server for MongoDB.
	EnginePSMDB Engine = "psmdb"
	// EnginePostgreSQL is Percona Distribution for PostgreSQL.
	EnginePostgreSQL Engine = "postgresql"
)

// Engines returns the engines of v1.
func Engines() []Engine {
	return []Engine{EnginePXC, EnginePSMDB, EnginePostgreSQL}
}

// OperatorName returns the name of the Percona operator that runs e: the
// name of its OLM package and of its Deployment. It returns "" for an
// unknown engine.
func (e Engine) OperatorName() string {
	switch e {
	case EnginePXC:
		return "percona-xtradb-cluster-operator"
	case EnginePSMDB:
		return "percona-server-mongodb-operator"
	case EnginePostgreSQL:
		return "percona-postgresql-operator"
	default:
		return ""
	}
}

// PerconaGVK returns the kind of the Percona custom resource v1 renders a
// DatabaseCluster of e into. It returns false for an unknown engine.
func (e Engine) PerconaGVK() (schema.GroupVersionKind, bool) {
	switch e {
	case EnginePXC:
		return schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"}, true
	case EnginePSMDB:
		return schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}, true
	case EnginePostgreSQL:
		return schema.GroupVersionKind{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGCluster"}, true
	default:
		return schema.GroupVersionKind{}, false
	}
}

// DatabaseClusterGVK returns the kind of v1's DatabaseCluster.
func DatabaseClusterGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseCluster"}
}

// ClusterServiceVersionGVK returns the kind of OLM's ClusterServiceVersion,
// through which v1 installed the Percona operators.
func ClusterServiceVersionGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "ClusterServiceVersion"}
}

// Groups of v1's own kinds.
const (
	// V1Group is the API group of v1's kinds.
	V1Group = "everest.percona.com"
	// V1EngineFeaturesGroup is the API group of v1's engine features, such
	// as SplitHorizonDNSConfig.
	V1EngineFeaturesGroup = "enginefeatures.everest.percona.com"
)

// IsV1Group reports whether group is one of v1's own API groups.
func IsV1Group(group string) bool {
	return group == V1Group || group == V1EngineFeaturesGroup
}
