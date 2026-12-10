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

package rbac

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	eventsv1 "k8s.io/api/events/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// The hooks the requirements table names, as the replay harness runs them:
// each calls the hand-written helper the RBAC handler calls today. Generated
// gates (openeverest#3820) call the same helpers.

type replayHook func(ctx context.Context, sh *rbacHandler, c *replayCall) error

type replayListHook func(ctx context.Context, sh *rbacHandler, c *replayCall, item json.RawMessage) (bool, error)

//nolint:gochecknoglobals,forcetypeassert // the hooks, by name; each adapter passes its operation's body type
var replayHooks = map[string]replayHook{
	"monitoringDestinationsReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		instance := c.body.(*corev1alpha1.Instance)
		return sh.enforceReadMonitoringDestinations(ctx, c.cluster, instance.GetNamespace(), instance.Spec.Monitoring, nil)
	},
	"instanceReferencesAuthorized": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		instance := c.body.(*corev1alpha1.Instance)
		return sh.ensureInstanceReferencesAuthorized(ctx, c.cluster, instance.GetNamespace(), instance.GetName(), nil, instance.Spec, true)
	},
	"userSecretReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		instance := c.body.(*corev1alpha1.Instance)
		return sh.ensureUserSecretReadable(ctx, c.cluster, instance.GetNamespace(), nil, instance.Spec)
	},
	"copiesPreset": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		instance := c.body.(*corev1alpha1.Instance)
		return sh.ensureCopiesPreset(ctx, c.cluster, instance, c.params["instancePreset"], c.params["clusterInstancePreset"])
	},
	"instanceChangeAuthorized": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		namespace, name := c.params["namespace"], c.params["instance"]
		current, err := sh.next.GetInstance(ctx, c.cluster, namespace, name)
		if err != nil {
			return err
		}
		updated, isInstance := c.body.(*corev1alpha1.Instance)
		if !isInstance {
			if updated, err = mergePatchInstance(current, c.body.([]byte)); err != nil {
				return err
			}
		}
		return sh.ensureInstanceChangeAuthorized(ctx, c.cluster, updated, current)
	},
	"presetReferencesAuthorized": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		return sh.ensureInstancePresetReferencesAuthorized(ctx, c.cluster, nil, c.body.(*corev1alpha1.InstancePreset))
	},
	"presetChangeAuthorized": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		preset := c.body.(*corev1alpha1.InstancePreset)
		current, err := sh.next.GetInstancePreset(ctx, c.cluster, preset.GetNamespace(), preset.GetName())
		if err != nil {
			return err
		}
		return sh.ensureInstancePresetReferencesAuthorized(ctx, c.cluster, current, preset)
	},
	"backupClassReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		backup := c.body.(*backupv1alpha1.Backup)
		class := rbac.ClusterObjectName(c.cluster, backup.Spec.ClassRef.Name)
		return sh.requireRef(ctx, "spec.classRef.name", rbac.ResourceBackupClasses, rbac.ActionRead, class)
	},
	"dataSourceReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		restore := c.body.(*backupv1alpha1.Restore)
		return sh.ensureDataSourceReadable(ctx, c.cluster, restore.GetNamespace(), restore.Spec.InstanceRef.Name, restore.Spec.DataSource)
	},
	"storageClassReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		return sh.requireStorageClassReadable(ctx, c.cluster, c.body.(*backupv1alpha1.BackupStorage))
	},
	"monitoringClassReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		destination := c.body.(*monitoringv1alpha1.MonitoringDestination)
		class := rbac.ClusterObjectName(c.cluster, destination.Spec.ClassRef.Name)
		return sh.requireRef(ctx, "spec.classRef.name", rbac.ResourceMonitoringClasses, rbac.ActionRead, class)
	},
	"credentialsUsable": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		var refs []secretRef
		switch body := c.body.(type) {
		case *backupv1alpha1.BackupStorage:
			refs = secretRefs(body.Spec.Authentication, body.Spec.TLS)
		case *monitoringv1alpha1.MonitoringDestination:
			refs = secretRefs(body.Spec.Authentication, body.Spec.TLS)
		default:
			return fmt.Errorf("credentialsUsable: unexpected body %T", c.body)
		}
		return sh.enforceUseSecrets(ctx, c.cluster, c.params["namespace"], refs, refs)
	},
	"credentialsUsableOnChange": func(ctx context.Context, sh *rbacHandler, c *replayCall) error {
		namespace, name := c.params["namespace"], c.params["name"]
		switch body := c.body.(type) {
		case *backupv1alpha1.BackupStorage:
			current, err := sh.next.GetBackupStorage(ctx, c.cluster, namespace, name)
			if err != nil {
				return err
			}
			return sh.enforceUseOnStorageSpecChange(ctx, c.cluster, current, body, secretRefs(body.Spec.Authentication, body.Spec.TLS))
		case []byte:
			var doc map[string]any
			if err := json.Unmarshal(body, &doc); err != nil || doc == nil {
				return errors.Join(valhandler.ErrInvalidRequest, errors.New("invalid patch: must be a JSON object"))
			}
			current, err := sh.next.GetBackupStorage(ctx, c.cluster, namespace, name)
			if err != nil {
				return err
			}
			patched, err := mergePatchBackupStorage(current, body)
			if err != nil {
				return err
			}
			return sh.enforceUseOnStorageSpecChange(ctx, c.cluster, current, patched, patchSecretRefs(body))
		case *monitoringv1alpha1.MonitoringDestination:
			stored, err := sh.next.GetMonitoringDestination(ctx, c.cluster, namespace, name)
			if err != nil {
				return err
			}
			if sameSpec(stored.Spec, body.Spec) {
				return nil
			}
			refs := secretRefs(body.Spec.Authentication, body.Spec.TLS)
			return sh.enforceUseSecrets(ctx, c.cluster, namespace, refs, refs)
		default:
			return fmt.Errorf("credentialsUsableOnChange: unexpected body %T", c.body)
		}
	},
}

//nolint:gochecknoglobals // the list hooks, by name
var replayListHooks = map[string]replayListHook{
	"eventReadable": func(ctx context.Context, sh *rbacHandler, c *replayCall, item json.RawMessage) (bool, error) {
		var ev eventsv1.Event
		if err := json.Unmarshal(item, &ev); err != nil {
			return false, err
		}
		return sh.canReadEvent(ctx, c.cluster, &ev)
	},
}

// replayPredicates are the predicates of conditions: whether a body, and the
// stored object it replaces, trigger the condition.
//
//nolint:gochecknoglobals // the predicates, by name
var replayPredicates = map[string]func(body, stored *corev1alpha1.InstanceSpec) bool{
	"startsBackups": func(body, stored *corev1alpha1.InstanceSpec) bool {
		if body.Backup == nil {
			return false
		}
		current := &corev1alpha1.InstanceBackupSpec{}
		if stored != nil && stored.Backup != nil {
			current = stored.Backup
		}
		storages := make(map[string]corev1alpha1.InstanceBackupStorage, len(current.Storages))
		for _, s := range current.Storages {
			storages[s.StorageRef.Name] = s
		}
		return slices.ContainsFunc(body.Backup.Storages, func(s corev1alpha1.InstanceBackupStorage) bool {
			return startsBackups(s, storages[s.StorageRef.Name], body.Backup.Enabled && !current.Enabled)
		})
	},
	"startsVolumeSnapshotBackups": func(body, stored *corev1alpha1.InstanceSpec) bool {
		if body.Backup == nil {
			return false
		}
		current := &corev1alpha1.InstanceBackupSpec{}
		if stored != nil && stored.Backup != nil {
			current = stored.Backup
		}
		return volumeSnapshotBackupsChanged(body.Backup, current)
	},
	"setsDataSource": func(body, stored *corev1alpha1.InstanceSpec) bool {
		if body.DataSource == nil {
			return false
		}
		return stored == nil || stored.DataSource == nil || !assert.ObjectsAreEqual(body.DataSource, stored.DataSource)
	},
}

// notHandlerHooks are the hooks the handler chain does not run, so the
// replay cannot: they belong to what reviews and the plugin proxy answer.
//
//nolint:gochecknoglobals // the hooks, by name
var notHandlerHooks = map[string]string{
	"eventObject":         "builds readEvents' object for a review; the handler filters events with eventReadable",
	"declaredPluginAsset": "exempts a plugin's declared static assets in the plugin proxy, tested in internal/server",
}

// TestReplayImplementsEveryHook checks the harness runs every hook the
// table names, so no operation is replayed with a check missing.
func TestReplayImplementsEveryHook(t *testing.T) {
	t.Parallel()

	for _, name := range rbac.AuthzHooks {
		_, hook := replayHooks[name]
		_, listHook := replayListHooks[name]
		_, predicate := replayPredicates[name]
		_, other := notHandlerHooks[name]
		assert.True(t, hook || listHook || predicate || other, "the table names hook %s, which the replay does not implement", name)
	}
	for _, names := range [][]string{mapKeys(replayHooks), mapKeys(replayListHooks), mapKeys(replayPredicates), mapKeys(notHandlerHooks)} {
		for _, name := range names {
			assert.Contains(t, rbac.AuthzHooks, name, "the replay implements hook %s, which the table does not name", name)
		}
	}
}

func mapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
