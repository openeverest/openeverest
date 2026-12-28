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

package switchover

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

const (
	// exportPlatformSecretsDir is where prepare exports the platform
	// Secrets: export/platform/secret/<name>.yaml.
	exportPlatformSecretsDir = "export/platform/secret"

	resourcePolicyAnnotation = "helm.sh/resource-policy"
	resourcePolicyKeep       = "keep"
)

// platformSecrets returns the names of the platform Secrets handed over to
// v2: the accounts, the JWT key, the revoked sessions and, when v1 serves
// HTTPS, its certificate.
func platformSecrets(values map[string]any) []string {
	names := []string{platform.V1AccountsSecretName, platform.V1JWTSecretName, platform.V1BlocklistSecretName}
	if on, name := serverTLS(values); on {
		names = append(names, name)
	}
	return names
}

// createPlatform hands the platform objects over to v2 before the v2 chart
// is installed, so that its server and controller start with them: they
// create those missing with defaults, RBAC off among them. The Secrets
// keep v1's data and lose Helm's ownership, so that the v2 chart, which
// leaves them out, can't adopt them and write new keys into them. The
// ConfigMaps get the plan's translation of v1's RBAC policy and settings.
// The export holds v1's versions, for rollback.
func (s *switcher) createPlatform(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	values, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	for _, name := range platformSecrets(values) {
		if err := s.handOverSecret(ctx, sc, name); err != nil {
			return err
		}
	}
	if err := s.handOverService(ctx, sc, l, values); err != nil {
		return err
	}
	if sc.Plan == nil {
		return nil
	}
	for _, cm := range sc.Plan.PlatformConfigMaps {
		if err := s.writeConfigMap(ctx, sc, cm); err != nil {
			return err
		}
	}
	return nil
}

// handOverSecret removes Helm's ownership metadata from the Secret name of
// the system namespace, or creates it from the export when it is gone.
func (s *switcher) handOverSecret(ctx context.Context, sc *steps.Context, name string) error {
	sec := &corev1.Secret{}
	err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: name}, sec)
	if apierrors.IsNotFound(err) {
		return s.restoreSecret(ctx, sc, name)
	}
	if err != nil {
		return fmt.Errorf("read the Secret %s/%s: %w", s.o.SystemNamespace, name, err)
	}
	ops := disownOps(sec.Annotations, sec.Labels)
	if len(ops) == 0 {
		return nil
	}
	ref := kube.ObjRef{APIVersion: "v1", Kind: kindSecret, Namespace: sec.Namespace, Name: sec.Name, UID: sec.UID}
	if _, err := patchRecorded(ctx, sc.Client, ref, nil, ops); err != nil {
		return err
	}
	sc.Out.Actionf("hand the Secret %s over to v2, with v1's data", ref.Key())
	return nil
}

// disownOps returns the JSON patch operations that remove Helm's ownership
// metadata, if the object has any, and have Helm keep the object rather
// than delete it.
func disownOps(annotations, labels map[string]string) []op {
	var ops []op
	for _, a := range []string{helmReleaseNameAnnotation, helmReleaseNamespaceAnnotation} {
		if _, ok := annotations[a]; ok {
			ops = append(ops, op{Op: opRemove, Path: "/metadata/annotations/" + pointerEscape(a)})
		}
	}
	if labels[managedByLabel] == helmManagedBy {
		ops = append(ops, op{Op: opRemove, Path: "/metadata/labels/" + pointerEscape(managedByLabel)})
	}
	if len(ops) == 0 || annotations[resourcePolicyAnnotation] == resourcePolicyKeep {
		return ops
	}
	if len(annotations) == 0 {
		return append(ops, op{Op: opAdd, Path: "/metadata/annotations", Value: map[string]string{resourcePolicyAnnotation: resourcePolicyKeep}})
	}
	return append(ops, op{Op: opAdd, Path: "/metadata/annotations/" + pointerEscape(resourcePolicyAnnotation), Value: resourcePolicyKeep})
}

// restoreSecret creates the platform Secret name from the export, if the
// export has it: v1 had it at prepare.
func (s *switcher) restoreSecret(ctx context.Context, sc *steps.Context, name string) error {
	path := filepath.Join(sc.Workdir, filepath.FromSlash(exportPlatformSecretsDir), name+".yaml")
	b, err := os.ReadFile(path) //nolint:gosec // the work directory the user chose.
	if errors.Is(err, fs.ErrNotExist) {
		sc.Out.Actionf("no Secret %s/%s, in the cluster or the export: v2 creates it", s.o.SystemNamespace, name)
		return nil
	}
	if err != nil {
		return err
	}
	old := &corev1.Secret{}
	if err := yaml.Unmarshal(b, old); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	sec := &corev1.Secret{Type: old.Type, Data: old.Data}
	sec.Name, sec.Namespace = name, s.o.SystemNamespace
	sec.Annotations = map[string]string{resourcePolicyAnnotation: resourcePolicyKeep}
	for k, v := range old.Annotations {
		if k != helmReleaseNameAnnotation && k != helmReleaseNamespaceAnnotation {
			sec.Annotations[k] = v
		}
	}
	if err := s.markOurs(ctx, sc, &sec.ObjectMeta); err != nil {
		return err
	}
	if err := sc.Client.Create(ctx, sec); err != nil {
		return fmt.Errorf("create the Secret %s/%s from the export: %w", sec.Namespace, name, err)
	}
	sc.Out.Actionf("create the Secret %s/%s from the export: it was gone", sec.Namespace, name)
	return nil
}

// writeConfigMap writes the plan's version of a platform ConfigMap over
// v1's, without Helm's ownership metadata.
func (s *switcher) writeConfigMap(ctx context.Context, sc *steps.Context, planned *unstructured.Unstructured) error {
	want := &corev1.ConfigMap{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(planned.Object, want); err != nil {
		return fmt.Errorf("read the planned ConfigMap %s: %w", planned.GetName(), err)
	}
	cm := &corev1.ConfigMap{}
	err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: want.Name}, cm)
	if apierrors.IsNotFound(err) {
		cm = &corev1.ConfigMap{Data: want.Data, BinaryData: want.BinaryData}
		cm.Name, cm.Namespace = want.Name, s.o.SystemNamespace
		cm.Labels = want.Labels
		cm.Annotations = map[string]string{resourcePolicyAnnotation: resourcePolicyKeep}
		maps.Copy(cm.Annotations, want.Annotations)
		if err := s.markOurs(ctx, sc, &cm.ObjectMeta); err != nil {
			return err
		}
		if err := sc.Client.Create(ctx, cm); err != nil {
			return fmt.Errorf("create the ConfigMap %s/%s: %w", cm.Namespace, cm.Name, err)
		}
		sc.Out.Actionf("create the ConfigMap %s/%s", cm.Namespace, cm.Name)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the ConfigMap %s/%s: %w", s.o.SystemNamespace, want.Name, err)
	}
	if sameData(cm, want) && len(disownOps(cm.Annotations, cm.Labels)) == 0 {
		return nil
	}
	cm.Data, cm.BinaryData = want.Data, want.BinaryData
	delete(cm.Annotations, helmReleaseNameAnnotation)
	delete(cm.Annotations, helmReleaseNamespaceAnnotation)
	if cm.Labels[managedByLabel] == helmManagedBy {
		delete(cm.Labels, managedByLabel)
	}
	if cm.Annotations == nil {
		cm.Annotations = make(map[string]string)
	}
	cm.Annotations[resourcePolicyAnnotation] = resourcePolicyKeep
	// Update carries the resourceVersion read: it fails rather than
	// overwrite a change made since.
	if err := sc.Client.Update(ctx, cm); err != nil {
		return fmt.Errorf("write the ConfigMap %s/%s for v2: %w", cm.Namespace, cm.Name, err)
	}
	sc.Out.Actionf("write the ConfigMap %s/%s for v2", cm.Namespace, cm.Name)
	return nil
}

func sameData(have, want *corev1.ConfigMap) bool {
	return maps.Equal(have.Data, want.Data) && reflect.DeepEqual(nilIfEmpty(have.BinaryData), nilIfEmpty(want.BinaryData))
}

func nilIfEmpty(m map[string][]byte) map[string][]byte {
	if len(m) == 0 {
		return nil
	}
	return m
}

// markOurs marks an object switch creates with the migration's ID.
func (s *switcher) markOurs(ctx context.Context, sc *steps.Context, meta interface {
	GetAnnotations() map[string]string
	SetAnnotations(annotations map[string]string)
},
) error {
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return err
	}
	a := meta.GetAnnotations()
	if a == nil {
		a = make(map[string]string)
	}
	a[state.CreatedByAnnotation] = p.MigrationID
	meta.SetAnnotations(a)
	return nil
}

// verifyPlatform checks that the platform objects carry no Helm ownership
// and that the ConfigMaps hold the plan's data.
func (s *switcher) verifyPlatform(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	values, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	for _, name := range platformSecrets(values) {
		sec := &corev1.Secret{}
		if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: name}, sec); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return err
		}
		if sec.Annotations[helmReleaseNameAnnotation] != "" {
			return fmt.Errorf("the Secret %s/%s still belongs to the Helm release %s", sec.Namespace, name, sec.Annotations[helmReleaseNameAnnotation])
		}
	}
	if err := s.verifyService(ctx, sc, l, values); err != nil {
		return err
	}
	if sc.Plan == nil {
		return nil
	}
	for _, planned := range sc.Plan.PlatformConfigMaps {
		want := &corev1.ConfigMap{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(planned.Object, want); err != nil {
			return err
		}
		cm := &corev1.ConfigMap{}
		if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: want.Name}, cm); err != nil {
			return fmt.Errorf("read the ConfigMap %s: %w", want.Name, err)
		}
		if !sameData(cm, want) {
			return fmt.Errorf("the ConfigMap %s/%s doesn't hold the plan's data", cm.Namespace, cm.Name)
		}
	}
	return nil
}
