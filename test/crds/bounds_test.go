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

package crds_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

// boundCase writes an object whose field at path is set to the value at
// the bound (accepted) and one past it (denied with denied).
type boundCase struct {
	name    string
	gvk     schema.GroupVersionKind
	spec    func() map[string]any
	path    []string
	at, too any
	denied  string
	// status sets the field under status with a status update after the
	// object is created, instead of under spec.
	status bool
	// metadataName sets the object's name instead of a field.
	metadataName bool
	// cluster marks a cluster-scoped kind.
	cluster bool
}

// TestBounds checks one bound of every kind: a value at the bound is
// accepted and one past it is denied, so a stored object can never hold a
// value a v1 bound would later reject.
func TestBounds(t *testing.T) {
	t.Parallel()

	chars := func(n int) string { return strings.Repeat("a", n) }
	instanceSpec := func() map[string]any {
		return map[string]any{"providerRef": map[string]any{"name": "percona-server-mongodb"}}
	}
	tests := []boundCase{
		{
			name: "Instance spec.version", gvk: corev1alpha1.GroupVersion.WithKind("Instance"), spec: instanceSpec,
			path: []string{"version"}, at: chars(63), too: chars(64), denied: "spec.version: Too long",
		},
		{
			name: "Instance component image", gvk: corev1alpha1.GroupVersion.WithKind("Instance"), spec: instanceSpec,
			path: []string{"components", "engine", "image"}, at: chars(512), too: chars(513), denied: "spec.components.engine.image: Too long",
		},
		{
			name: "Instance Service annotation value", gvk: corev1alpha1.GroupVersion.WithKind("Instance"), spec: instanceSpec,
			path: []string{"components", "engine", "service", "annotations"},
			at:   map[string]any{"example.com/a": chars(4096)}, too: map[string]any{"example.com/a": chars(4097)},
			denied: "annotation keys must be at most 317 characters and values at most 4096",
		},
		{
			name: "Instance status.version", gvk: corev1alpha1.GroupVersion.WithKind("Instance"), spec: instanceSpec, status: true,
			path: []string{"version"}, at: chars(63), too: chars(64), denied: "status.version: Too long",
		},
		{
			name: "InstancePreset spec.version", gvk: corev1alpha1.GroupVersion.WithKind("InstancePreset"), spec: instanceSpec,
			path: []string{"version"}, at: chars(63), too: chars(64), denied: "spec.version: Too long",
		},
		{
			name: "ClusterInstancePreset component version", gvk: corev1alpha1.GroupVersion.WithKind("ClusterInstancePreset"), cluster: true, spec: instanceSpec,
			path: []string{"components", "engine", "version"}, at: chars(63), too: chars(64), denied: "spec.components.engine.version: Too long",
		},
		{
			name: "Provider component image", gvk: corev1alpha1.GroupVersion.WithKind("Provider"), cluster: true, spec: emptySpec,
			path:   []string{"componentTypes", "mongod", "versions"},
			at:     []any{map[string]any{"version": "8.0.12", "image": chars(512)}},
			too:    []any{map[string]any{"version": "8.0.12", "image": chars(513)}},
			denied: "spec.componentTypes.mongod.versions[0].image: Too long",
		},
		{
			name: "Provider bundle component version", gvk: corev1alpha1.GroupVersion.WithKind("Provider"), cluster: true, spec: emptySpec,
			path:   []string{"versions"},
			at:     []any{map[string]any{"name": "8.0.12", "components": map[string]any{"engine": chars(63)}}},
			too:    []any{map[string]any{"name": "8.0.12", "components": map[string]any{"engine": chars(64)}}},
			denied: "component versions must be at most 63 characters",
		},
		{
			name: "Backup spec.scheduleName", gvk: backupv1alpha1.GroupVersion.WithKind("Backup"), spec: backupSpec,
			path: []string{"scheduleName"}, at: chars(63), too: chars(64), denied: "spec.scheduleName: Too long",
		},
		{
			name: "Backup status.message", gvk: backupv1alpha1.GroupVersion.WithKind("Backup"), spec: backupSpec, status: true,
			path: []string{"message"}, at: chars(32768), too: chars(32769), denied: "status.message: Too long",
		},
		{
			name: "BackupClass storage class auth mode", gvk: backupv1alpha1.GroupVersion.WithKind("BackupClass"), cluster: true, spec: backupClassSpec,
			path:   []string{"backupStorageClasses"},
			at:     []any{map[string]any{"name": "s3", "authModes": []any{"A" + chars(62)}}},
			too:    []any{map[string]any{"name": "s3", "authModes": []any{"A" + chars(63)}}},
			denied: "spec.backupStorageClasses[0].authModes[0]: Too long",
		},
		{
			name: "BackupImport status.message", gvk: backupv1alpha1.GroupVersion.WithKind("BackupImport"), status: true,
			spec: func() map[string]any {
				return map[string]any{"classRef": map[string]any{"name": "percona-server-mongodb"}, "storageRef": map[string]any{"name": "s3"}}
			},
			path: []string{"message"}, at: chars(32768), too: chars(32769), denied: "status.message: Too long",
		},
		{
			name: "BackupStorage name", gvk: backupv1alpha1.GroupVersion.WithKind("BackupStorage"), metadataName: true,
			spec: func() map[string]any {
				return map[string]any{
					"backupStorageClassRef": map[string]any{"name": "s3"},
					"location":              map[string]any{"objectStore": map[string]any{"bucket": "backups"}},
					"authentication":        map[string]any{"mode": "WorkloadIdentity"},
				}
			},
			at: chars(63), too: chars(64), denied: "a BackupStorage name must be at most 63 characters",
		},
		{
			name: "BackupStorageClass auth mode name", gvk: backupv1alpha1.GroupVersion.WithKind("BackupStorageClass"), cluster: true, spec: emptySpec,
			path:   []string{"authModes"},
			at:     []any{map[string]any{"name": "A" + chars(62), "credentials": map[string]any{"required": []any{"key"}}}},
			too:    []any{map[string]any{"name": "A" + chars(63), "credentials": map[string]any{"required": []any{"key"}}}},
			denied: "spec.authModes[0].name: Too long",
		},
		{
			name: "Restore status.message", gvk: backupv1alpha1.GroupVersion.WithKind("Restore"), status: true,
			spec: func() map[string]any { return specOfObject(restoreObject("")) },
			path: []string{"message"}, at: chars(32768), too: chars(32769), denied: "status.message: Too long",
		},
		{
			name: "Plugin spec.vendor", gvk: extensionsv1alpha1.GroupVersion.WithKind("Plugin"), cluster: true,
			spec: func() map[string]any { return map[string]any{"displayName": "SQL Explorer"} },
			path: []string{"vendor"}, at: chars(63), too: chars(64), denied: "spec.vendor: Too long",
		},
		{
			name: "MonitoringClass required kind", gvk: monitoringv1alpha1.GroupVersion.WithKind("MonitoringClass"), cluster: true,
			spec: func() map[string]any {
				return map[string]any{
					"controllerName":   "example.com/monitoring",
					"extensionManaged": map[string]any{},
					"authModes":        []any{map[string]any{"name": "Anonymous"}},
				}
			},
			path: []string{"extensionManaged", "requires", "kinds"}, at: []any{chars(253)}, too: []any{chars(254)},
			denied: "spec.extensionManaged.requires.kinds[0]: Too long",
		},
		{
			name: "MonitoringDestination authentication mode", gvk: monitoringv1alpha1.GroupVersion.WithKind("MonitoringDestination"),
			spec: func() map[string]any { return map[string]any{"classRef": map[string]any{"name": "prometheus"}} },
			path: []string{"authentication", "mode"}, at: "Anonymous", too: "A" + chars(63), denied: "spec.authentication.mode: Too long",
		},
		{
			name: "MonitoringBinding status condition count", gvk: monitoringv1alpha1.GroupVersion.WithKind("MonitoringBinding"), status: true,
			spec: func() map[string]any {
				return map[string]any{"instanceRef": map[string]any{"name": "db"}, "destinationRef": map[string]any{"name": "prometheus"}}
			},
			path: []string{"conditions"}, at: conditions(32), too: conditions(33), denied: "status.conditions: Too many",
		},
	}

	c, ns := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for i, value := range []any{tt.at, tt.too} {
				obj := &unstructured.Unstructured{Object: map[string]any{"spec": tt.spec()}}
				obj.SetGroupVersionKind(tt.gvk)
				obj.SetGenerateName("bounds-")
				if !tt.cluster {
					obj.SetNamespace(ns)
				}
				want := ""
				if i == 1 {
					want = tt.denied
				}
				switch {
				case tt.metadataName:
					name, _ := value.(string)
					obj.SetName(name)
					assertDenied(t, c.Create(t.Context(), obj), want)
				case tt.status:
					require.NoError(t, c.Create(t.Context(), obj))
					require.NoError(t, unstructured.SetNestedField(obj.Object, value, append([]string{"status"}, tt.path...)...))
					assertDenied(t, c.Status().Update(t.Context(), obj), want)
				default:
					set(value, tt.path...)(specOf(t, obj))
					assertDenied(t, c.Create(t.Context(), obj), want)
				}
			}
		})
	}
}

func emptySpec() map[string]any { return map[string]any{} }

func backupSpec() map[string]any {
	return specOfObject(backupObject(""))
}

func specOfObject(obj *unstructured.Unstructured) map[string]any {
	spec, _ := obj.Object["spec"].(map[string]any)
	return spec
}

// conditions returns n conditions of distinct types.
func conditions(n int) []any {
	out := make([]any, 0, n)
	for i := range n {
		out = append(out, map[string]any{
			"type": "Type" + strings.Repeat("a", i), "status": "True", "reason": "Reason", "message": "",
			"lastTransitionTime": "2026-01-01T00:00:00Z",
		})
	}
	return out
}
