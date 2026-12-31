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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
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

// createPlatform writes v2's platform objects before the v2 chart is
// installed, so that its server and controller start with them: they
// create those missing with defaults, RBAC off among them. They are new
// objects under v2's names, the table of internal/v1tov2/names says
// which: the accounts, converted from v1's, the initial admin password
// while admin's is the generated one, and the ConfigMaps of the plan,
// v1's RBAC policy translated and its settings. v1's are left as they
// are, for rollback, until finalize; the JWT key and the revoked sessions
// aren't carried over, so every user logs in once more. The server's TLS
// Secret and its Service keep v1's names, and lose Helm's ownership, so
// that the v2 chart, which leaves them out, can't adopt them; the Service
// goes to v2's controller, which points it at v2's server. Last, the
// system Namespace is marked as switched, for core's guards against
// running next to v1.
func (s *switcher) createPlatform(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	values, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	if on, name := serverTLS(values); on {
		if err := s.handOverSecret(ctx, sc, name); err != nil {
			return err
		}
	}
	if err := s.handOverService(ctx, sc, l, values); err != nil {
		return err
	}
	if err := s.createAccounts(ctx, sc); err != nil {
		return err
	}
	if sc.Plan != nil {
		for _, cm := range sc.Plan.PlatformConfigMaps {
			if err := s.writeConfigMap(ctx, sc, cm); err != nil {
				return err
			}
		}
	}
	return s.markSwitched(ctx, sc)
}

// createAccounts creates v2's accounts, and the initial admin password,
// from v1's accounts Secret, or from the export when it is gone.
func (s *switcher) createAccounts(ctx context.Context, sc *steps.Context) error {
	v1, err := s.v1Secret(ctx, sc, names.V1(names.Accounts))
	if err != nil || v1 == nil {
		return err
	}
	ns := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: s.o.SystemNamespace}, ns); err != nil {
		return fmt.Errorf("read the Namespace %s: %w", s.o.SystemNamespace, err)
	}
	secrets, err := platform.Accounts(s.o.SystemNamespace, ns.UID, v1)
	if err != nil {
		return err
	}
	for _, sec := range secrets {
		if err := s.createSecret(ctx, sc, sec); err != nil {
			return err
		}
	}
	return nil
}

// v1Secret returns v1's platform Secret name, read from the cluster or,
// when it is gone, from the export; nil when neither has it.
func (s *switcher) v1Secret(ctx context.Context, sc *steps.Context, name string) (*corev1.Secret, error) {
	sec := &corev1.Secret{}
	err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: name}, sec)
	if err == nil {
		return sec, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("read the Secret %s/%s: %w", s.o.SystemNamespace, name, err)
	}
	exported, err := s.exportedSecret(sc, name)
	if err != nil {
		return nil, err
	}
	if exported == nil {
		sc.Out.Actionf("no Secret %s/%s, in the cluster or the export: v2 creates its own", s.o.SystemNamespace, name)
		return nil, nil //nolint:nilnil // none
	}
	sc.Out.Actionf("read the Secret %s/%s from the export: it is gone from the cluster", s.o.SystemNamespace, name)
	return exported, nil
}

// exportedSecret returns the Secret name of the export, nil when the
// export doesn't have it: v1 didn't at prepare.
func (s *switcher) exportedSecret(sc *steps.Context, name string) (*corev1.Secret, error) {
	path := filepath.Join(sc.Workdir, filepath.FromSlash(exportPlatformSecretsDir), name+".yaml")
	b, err := os.ReadFile(path) //nolint:gosec // the work directory the user chose.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // none
	}
	if err != nil {
		return nil, err
	}
	sec := &corev1.Secret{}
	if err := yaml.Unmarshal(b, sec); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return sec, nil
}

// createSecret creates want, marked as switch's, unless switch created it
// already: v2 may have written to it since, at a login. An object of
// that name switch didn't create is an error.
func (s *switcher) createSecret(ctx context.Context, sc *steps.Context, want *corev1.Secret) error {
	live := &corev1.Secret{}
	err := sc.Client.Get(ctx, client.ObjectKey{Namespace: want.Namespace, Name: want.Name}, live)
	if err == nil {
		return s.checkOurs(ctx, sc, kindSecret, &live.ObjectMeta)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("read the Secret %s/%s: %w", want.Namespace, want.Name, err)
	}
	if err := s.markOurs(ctx, sc, &want.ObjectMeta); err != nil {
		return err
	}
	if err := sc.Client.Create(ctx, want); err != nil {
		return fmt.Errorf("create the Secret %s/%s: %w", want.Namespace, want.Name, err)
	}
	sc.Out.Actionf("create the Secret %s/%s from v1's %s", want.Namespace, want.Name, names.V1(names.Accounts))
	return nil
}

// checkOurs returns an error unless switch created the object of kind
// meta, in this migration.
func (s *switcher) checkOurs(ctx context.Context, sc *steps.Context, kind string, meta *metav1.ObjectMeta) error {
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return err
	}
	if meta.Annotations[state.CreatedByAnnotation] == p.MigrationID {
		return nil
	}
	return fmt.Errorf("the %s %s/%s exists, and this migration didn't create it: v2 would start with it rather than with v1's."+
		" Delete it if v2 needn't keep it, then run switch again", kind, meta.Namespace, meta.Name,
	)
}

// markSwitched annotates the system Namespace with the migration's ID,
// contract.SwitchedAnnotation, before core is installed in it, and labels
// it common.OriginLabel=v1, which core's telemetry reports as
// install_origin. And it labels each DB namespace with v2's marker,
// common.ManagedNamespaceLabel, by which v2 finds the namespaces it
// manages: v1's, app.kubernetes.io/managed-by=everest, stays until
// finalize, for rollback.
func (s *switcher) markSwitched(ctx context.Context, sc *steps.Context) error {
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return err
	}
	ns := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: s.o.SystemNamespace}, ns); err != nil {
		return fmt.Errorf("read the Namespace %s: %w", s.o.SystemNamespace, err)
	}
	ref := kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: ns.Name, UID: ns.UID}
	var ops []op
	if ns.Annotations[contract.SwitchedAnnotation] != p.MigrationID {
		ops = append(ops, annotationOp(ns.Annotations, contract.SwitchedAnnotation, p.MigrationID))
	}
	if ns.Labels[common.OriginLabel] != common.OriginV1 {
		ops = append(ops, labelOp(ns.Labels, common.OriginLabel, common.OriginV1))
	}
	if len(ops) > 0 {
		if _, err := patchRecorded(ctx, sc.Client, ref, nil, ops); err != nil {
			return err
		}
		sc.Out.Actionf("annotate the Namespace %s %s=%s and label it %s=%s, for v2 to know it is migrated",
			ns.Name, contract.SwitchedAnnotation, p.MigrationID, common.OriginLabel, common.OriginV1,
		)
	}
	for _, name := range sc.Lock.V1.DBNamespaces {
		if err := s.markManaged(ctx, sc, name); err != nil {
			return err
		}
	}
	return nil
}

// markManaged labels the DB namespace name with v2's marker,
// common.ManagedNamespaceLabel.
func (s *switcher) markManaged(ctx context.Context, sc *steps.Context, name string) error {
	ns := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: name}, ns); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("read the Namespace %s: %w", name, err)
	}
	if ns.Labels[common.ManagedNamespaceLabel] == common.ManagedNamespaceValue {
		return nil
	}
	ref := kube.ObjRef{APIVersion: "v1", Kind: kindNamespace, Name: ns.Name, UID: ns.UID}
	if _, err := patchRecorded(ctx, sc.Client, ref, nil, []op{labelOp(ns.Labels, common.ManagedNamespaceLabel, common.ManagedNamespaceValue)}); err != nil {
		return err
	}
	sc.Out.Actionf("label the Namespace %s %s=%s, for v2 to manage it", ns.Name, common.ManagedNamespaceLabel, common.ManagedNamespaceValue)
	return nil
}

// labelOp returns the JSON patch operation that sets the label key of an
// object with labels to value.
func labelOp(labels map[string]string, key, value string) op {
	if len(labels) == 0 {
		return op{Op: opAdd, Path: "/metadata/labels", Value: map[string]string{key: value}}
	}
	return op{Op: opAdd, Path: "/metadata/labels/" + pointerEscape(key), Value: value}
}

// annotationOp returns the JSON patch operation that sets the annotation
// key of an object with annotations to value.
func annotationOp(annotations map[string]string, key, value string) op {
	if len(annotations) == 0 {
		return op{Op: opAdd, Path: "/metadata/annotations", Value: map[string]string{key: value}}
	}
	return op{Op: opAdd, Path: "/metadata/annotations/" + pointerEscape(key), Value: value}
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

// restoreSecret creates the Secret name, handed over in place, from the
// export, if the export has it: v1 had it at prepare.
func (s *switcher) restoreSecret(ctx context.Context, sc *steps.Context, name string) error {
	old, err := s.exportedSecret(sc, name)
	if err != nil {
		return err
	}
	if old == nil {
		sc.Out.Actionf("no Secret %s/%s, in the cluster or the export: v2 creates it", s.o.SystemNamespace, name)
		return nil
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

// writeConfigMap creates the plan's ConfigMap planned, under v2's name,
// marked as switch's, or updates its data when switch created it already.
// An object of that name switch didn't create is an error.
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
	if err := s.checkOurs(ctx, sc, kindConfigMap, &cm.ObjectMeta); err != nil {
		return err
	}
	if sameData(cm, want) {
		return nil
	}
	cm.Data, cm.BinaryData = want.Data, want.BinaryData
	// Update carries the resourceVersion read: it fails rather than
	// overwrite a change made since.
	if err := sc.Client.Update(ctx, cm); err != nil {
		return fmt.Errorf("write the ConfigMap %s/%s for v2: %w", cm.Namespace, cm.Name, err)
	}
	sc.Out.Actionf("write the plan's data to the ConfigMap %s/%s", cm.Namespace, cm.Name)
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

// verifyPlatform checks that the server's TLS Secret carries no Helm
// ownership, that v2's accounts exist when v1's did, that the ConfigMaps
// hold the plan's data, and that the system Namespace is marked as
// switched.
func (s *switcher) verifyPlatform(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	values, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	if on, name := serverTLS(values); on {
		sec := &corev1.Secret{}
		err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: name}, sec)
		if ignoreNotFound(err) != nil {
			return err
		}
		if err == nil && sec.Annotations[helmReleaseNameAnnotation] != "" {
			return fmt.Errorf("the Secret %s/%s still belongs to the Helm release %s", sec.Namespace, name, sec.Annotations[helmReleaseNameAnnotation])
		}
	}
	if err := s.verifyService(ctx, sc, l, values); err != nil {
		return err
	}
	if err := s.verifyAccounts(ctx, sc); err != nil {
		return err
	}
	if sc.Plan != nil {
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
	}
	p, err := sc.Progress.Load(ctx)
	if err != nil {
		return err
	}
	ns := &corev1.Namespace{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Name: s.o.SystemNamespace}, ns); err != nil {
		return fmt.Errorf("read the Namespace %s: %w", s.o.SystemNamespace, err)
	}
	if got := ns.Annotations[contract.SwitchedAnnotation]; got != p.MigrationID {
		return fmt.Errorf("the Namespace %s has %s=%q, not this migration's ID %s", ns.Name, contract.SwitchedAnnotation, got, p.MigrationID)
	}
	if got := ns.Labels[common.OriginLabel]; got != common.OriginV1 {
		return fmt.Errorf("the Namespace %s has %s=%q, not %s", ns.Name, common.OriginLabel, got, common.OriginV1)
	}
	for _, name := range sc.Lock.V1.DBNamespaces {
		db := &corev1.Namespace{}
		if err := sc.Client.Get(ctx, client.ObjectKey{Name: name}, db); err != nil {
			return fmt.Errorf("read the Namespace %s: %w", name, err)
		}
		if db.Labels[common.ManagedNamespaceLabel] != common.ManagedNamespaceValue {
			return fmt.Errorf("the Namespace %s has no %s=%s", name, common.ManagedNamespaceLabel, common.ManagedNamespaceValue)
		}
	}
	return nil
}

// verifyAccounts checks that v2's accounts exist when v1's do.
func (s *switcher) verifyAccounts(ctx context.Context, sc *steps.Context) error {
	v1, err := s.v1Secret(ctx, sc, names.V1(names.Accounts))
	if err != nil || v1 == nil {
		return err
	}
	sec := &corev1.Secret{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: s.o.SystemNamespace, Name: names.V2(names.Accounts)}, sec); err != nil {
		return fmt.Errorf("read the Secret %s/%s: %w", s.o.SystemNamespace, names.V2(names.Accounts), err)
	}
	return nil
}

func ignoreNotFound(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
