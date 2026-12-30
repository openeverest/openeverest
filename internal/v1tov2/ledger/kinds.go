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
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// Groups of v1's own kinds.
const (
	// V1Group is the API group of v1's kinds.
	V1Group = inventory.V1Group
	// V1EngineFeaturesGroup is the API group of v1's engine features, such
	// as SplitHorizonDNSConfig.
	V1EngineFeaturesGroup = inventory.V1EngineFeaturesGroup
)

// Names of kinds and groups the ledger looks at.
const (
	kindNamespace = "Namespace"
	kindCRD       = "CustomResourceDefinition"
	kindSecret    = "Secret"
	olmGroup      = "operators.coreos.com"
	v1Version     = "v1alpha1"
)

// IsV1Group reports whether group is one of v1's own API groups.
func IsV1Group(group string) bool {
	return inventory.IsV1Group(group)
}

// v1Kinds are v1's kinds, which the ledger lists whether or not the
// cluster's CRDs say so; the CRDs add any other.
func v1Kinds() []schema.GroupVersionKind {
	gv := schema.GroupVersion{Group: V1Group, Version: v1Version}
	kinds := make([]schema.GroupVersionKind, 0, 11)
	for _, k := range []string{
		"DatabaseCluster", "DatabaseClusterBackup", "DatabaseClusterRestore", "DatabaseEngine",
		"BackupStorage", "MonitoringConfig", "DataImportJob", "DataImporter",
		"LoadBalancerConfig", "PodSchedulingPolicy",
	} {
		kinds = append(kinds, gv.WithKind(k))
	}
	return append(kinds, schema.GroupVersionKind{Group: V1EngineFeaturesGroup, Version: v1Version, Kind: "SplitHorizonDNSConfig"})
}

// OLM's kinds.
//
//nolint:gochecknoglobals // immutable kinds
var (
	SubscriptionGVK          = schema.GroupVersionKind{Group: olmGroup, Version: v1Version, Kind: "Subscription"}
	ClusterServiceVersionGVK = inventory.ClusterServiceVersionGVK()
	InstallPlanGVK           = schema.GroupVersionKind{Group: olmGroup, Version: v1Version, Kind: "InstallPlan"}
	OperatorGroupGVK         = schema.GroupVersionKind{Group: olmGroup, Version: "v1", Kind: "OperatorGroup"}
	CatalogSourceGVK         = schema.GroupVersionKind{Group: olmGroup, Version: v1Version, Kind: "CatalogSource"}
	OperatorGVK              = schema.GroupVersionKind{Group: olmGroup, Version: "v1", Kind: "Operator"}
	APIServiceGVK            = schema.GroupVersionKind{Group: "apiregistration.k8s.io", Version: "v1", Kind: "APIService"}
	CRDGVK                   = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: kindCRD}
)

// PerconaOperationKinds returns the kinds of the backups and restores of
// engine e's Percona operator.
func PerconaOperationKinds(e inventory.Engine) []schema.GroupVersionKind {
	gvk, ok := e.PerconaGVK()
	if !ok {
		return nil
	}
	return []schema.GroupVersionKind{gvk.GroupVersion().WithKind(gvk.Kind + "Backup"), gvk.GroupVersion().WithKind(gvk.Kind + "Restore")}
}

// clusterScoped are the kinds a v1 release renders that aren't namespaced,
// for clients that can't tell.
//
//nolint:gochecknoglobals // immutable lookup table
var clusterScoped = map[string]bool{
	kindNamespace: true, kindCRD: true, "ClusterRole": true, "ClusterRoleBinding": true,
	"ValidatingWebhookConfiguration": true, "MutatingWebhookConfiguration": true, "APIService": true,
	"PriorityClass": true, "StorageClass": true, "PersistentVolume": true, "ValidatingAdmissionPolicy": true,
	"ValidatingAdmissionPolicyBinding": true, "MutatingAdmissionPolicy": true, "MutatingAdmissionPolicyBinding": true,
	"LoadBalancerConfig": true, "PodSchedulingPolicy": true, "DataImporter": true,
}

// isFinalizerSwitchStrips reports whether switch strips finalizer f from a
// v1 object, or from a Percona backup when backup is set.
func isFinalizerSwitchStrips(f string, backup bool) bool {
	if backup {
		return f == "percona.com/delete-backup" || f == "delete-backup"
	}
	return f == "foregroundDeletion" || (strings.HasPrefix(f, V1Group+"/") && f != InUseProtectionFinalizer)
}

// InUseProtectionFinalizer is v1's finalizer on BackupStorages and
// MonitoringConfigs in use. switch keeps it, so that v1's storages outlive
// switch while v2's take over their Secrets; finalize removes it.
const InUseProtectionFinalizer = V1Group + "/in-use-protection"
