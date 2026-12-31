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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/structured-merge-diff/v6/value"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/api/v2/contract/referents"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/backupclass"
)

// =============================================================================
// CORE ABSTRACTION: The Context handle
// =============================================================================

// Context is the main handle for working with an Instance.
// It provides a simplified interface that hides Kubernetes complexity.
type Context struct {
	ctx          context.Context
	client       client.Client
	in           *oecorev1.Instance
	providerName string

	// apiReader reads the metadata Apply and ApplyShared check before they
	// write. The runtime sets it to read the API server rather than a cache,
	// so that no informer starts for every kind a provider applies.
	apiReader client.Reader

	// dataSourceStatus is staged by ReconcileDataSource so the reconciler can
	// flush the corresponding condition onto the Instance after Sync. It is
	// nil when the provider has not invoked the helper this reconcile pass.
	dataSourceStatus *DataSourceStatus

	// pendingMaintenance collects the actions RequestMaintenance held this
	// reconcile pass; the reconciler flushes them to
	// status.pendingMaintenance after Sync.
	pendingMaintenance []oecorev1.PendingMaintenanceAction

	// approvedMaintenance collects the tokens of disruptive actions
	// RequestMaintenance approved this pass, so the reconciler can count
	// Sync failures against them.
	approvedMaintenance []string

	// blockedMaintenance holds tokens whose retries are exhausted; the
	// reconciler sets it before Sync and RequestMaintenance holds them
	// despite approval.
	blockedMaintenance map[string]struct{}

	// maintenanceBreakerHeld reports that at least one action was held this
	// pass because its retries were exhausted.
	maintenanceBreakerHeld bool

	// maintenanceStopHeld reports that at least one action was held this
	// pass because the Instance is stopped.
	maintenanceStopHeld bool

	// maintenanceRequested reports that the provider invoked
	// RequestMaintenance at least once this pass, so the staged pending set
	// is authoritative even when Sync later fails.
	maintenanceRequested bool

	// labelledComponents holds the components PodLabels was called for this
	// pass; the reconciler counts their pods into status.components.
	labelledComponents map[string]struct{}

	// monitoringResults collects the per-binding outcomes staged with
	// SetMonitoringBindingResult; the reconciler writes them on the
	// bindings' Configured condition after Sync.
	monitoringResults map[string]bindingResult

	// monitoringIntegrations holds the integrations the provider renders,
	// set by the reconciler before Sync.
	monitoringIntegrations []string

	// backupStorages caches BackupStorages for the pass; the reconciler
	// reads the verdicts back after Sync.
	backupStorages []ResolvedBackupStorage

	// backupClassConfigurationUsable reports whether the runtime's generic
	// BackupClass limits and schemas accept the Instance's backup settings.
	backupClassConfigurationUsable bool

	// backupStorageRejections holds the verdicts staged with
	// RejectBackupStorage, keyed by BackupStorage name.
	backupStorageRejections map[string]backupStorageRejection

	// volumeSnapshot caches BackupVolumeSnapshot for the pass, and
	// volumeSnapshotResolved says it was resolved; the reconciler reads the
	// verdict back after Sync.
	volumeSnapshot         *ResolvedVolumeSnapshot
	volumeSnapshotResolved bool

	// volumeSnapshotRejection holds the verdict staged with
	// RejectVolumeSnapshot.
	volumeSnapshotRejection *backupStorageRejection

	// backupPathStyle is how the provider lays out backup paths, set by
	// the runtime from BackupPathStyleProvider.
	backupPathStyle backupv1.BackupPathStyle
}

// NewContext creates a new Context handle (used internally by the reconciler).
func NewContext(ctx context.Context, c client.Client, in *oecorev1.Instance, providerName string) *Context {
	return &Context{
		ctx: ctx, client: c, apiReader: c, in: in, providerName: providerName,
		backupClassConfigurationUsable: true,
	}
}

// BackupClassConfigurationUsable reports whether the runtime's pre-Sync
// checks of BackupClass-level limits and schemas passed. It does not report
// whether provider-specific settings, storages, credentials, secrets, or
// backup operations are usable.
func (c *Context) BackupClassConfigurationUsable() bool {
	return c.backupClassConfigurationUsable
}

// SetBackupClassConfigurationUsable sets the result of the runtime's generic
// BackupClass validation. Providers must not call this method.
func (c *Context) SetBackupClassConfigurationUsable(usable bool) {
	c.backupClassConfigurationUsable = usable
}

// SetAPIReader sets the uncached reader Apply and ApplyShared read an
// object's owner references with, which is the client until it is set. It is
// set by the runtime; providers do not call it.
func (c *Context) SetAPIReader(r client.Reader) {
	c.apiReader = r
}

// Context returns the underlying context.Context.
func (c *Context) Context() context.Context {
	return c.ctx
}

// Client returns the underlying Kubernetes client.
func (c *Context) Client() client.Client {
	return c.client
}

// Spec returns the instance specification.
func (c *Context) Spec() *oecorev1.InstanceSpec {
	return &c.in.Spec
}

// Name returns the instance name.
func (c *Context) Name() string {
	return c.in.Name
}

// Namespace returns the instance namespace.
func (c *Context) Namespace() string {
	return c.in.Namespace
}

// Labels returns the instance labels.
func (c *Context) Labels() map[string]string {
	return c.in.Labels
}

// Annotations returns the instance annotations.
func (c *Context) Annotations() map[string]string {
	return c.in.Annotations
}

// ComponentsOfType returns the components of a given type, keyed by name.
func (c *Context) ComponentsOfType(componentType string) map[string]oecorev1.ComponentSpec {
	return c.in.GetComponentsOfType(componentType)
}

// PodLabels returns the labels to set on the pods of the named component,
// typically through the pod labels field of the operator's custom resource.
// The runtime counts the pods carrying them into the Instance's
// status.components, which requires list and watch permission on pods.
// Call it during Sync for every component in spec.components.
func (c *Context) PodLabels(component string) map[string]string {
	if c.labelledComponents == nil {
		c.labelledComponents = make(map[string]struct{})
	}
	c.labelledComponents[component] = struct{}{}

	return map[string]string{
		contract.ProviderLabel: c.providerName,
		InstanceLabel:          c.Name(),
		ComponentLabel:         component,
	}
}

// LabelledComponents returns, sorted, the components PodLabels was called for
// (used internally by the reconciler).
func (c *Context) LabelledComponents() []string {
	return slices.Sorted(maps.Keys(c.labelledComponents))
}

// Instance returns the underlying Instance for direct access.
func (c *Context) Instance() *oecorev1.Instance {
	return c.in
}

// ProviderSpec fetches the Provider CR spec from the controller-runtime cache.
// This returns an always up-to-date version of the spec without hitting the
// Kubernetes API server, as reads go through the controller-runtime informer cache.
func (c *Context) ProviderSpec() (*oecorev1.ProviderSpec, error) {
	provider := &oecorev1.Provider{}
	if err := c.client.Get(c.ctx, client.ObjectKey{Name: c.providerName}, provider); err != nil {
		return nil, fmt.Errorf("failed to get provider spec: %w", err)
	}
	return &provider.Spec, nil
}

// =============================================================================
// RESOURCE OPERATIONS
// =============================================================================

// Apply server-side applies obj as an object the Instance controls: it makes
// the Instance obj's controller owner, so the object is deleted with the
// Instance. With WithoutOwner, it applies obj as an object the Instance
// manages without owning it instead.
//
// Apply never takes over an object the Instance does not manage. When obj
// exists already, Apply writes it only if the Instance is its controller
// owner, or if the object has no controller and its InstanceUIDAnnotation
// holds the Instance's UID, as Apply with WithoutOwner leaves it. Otherwise
// Apply changes nothing and returns a *ResourceNotControlledError, which the
// runtime reports on the Instance's Synced condition with reason
// ResourceNotControlled. An Instance named like an object created outside
// it, such as a cluster of the same name, would otherwise take that object
// over and delete it with the Instance. To hand such an object over, add an
// owner reference to the Instance with controller set to true; the next
// Apply applies over it. To write fields into an object that someone else
// created and keeps, use ApplyShared.
//
// Before it writes, Apply reads the object's metadata from the API server,
// which needs get permission on its kind.
//
// Rules:
//   - Build the whole desired object every time. Fields you stop setting are
//     removed; fields you never set are left to the engine operator.
//   - Zero scalars (false, 0, "") and non-nil pointers to empty structs
//     (emptyDir: {}) count as set. Nil fields and empty non-pointer
//     omitempty structs do not, so CRD defaults nested directly under such
//     a struct are not applied either.
//   - Pass a freshly built object, never one from Get.
//
// Emptying a pointer struct you previously filled (&EmptyDirVolumeSource{}
// after one with SizeLimit) still fails: SSA stores it as null, and that {}
// cannot be told apart from a deliberate one.
//
// obj is not updated with the server response; use Get to read it back.
func (c *Context) Apply(obj client.Object, opts ...ApplyOption) error {
	var o applyOptions
	for _, opt := range opts {
		opt(&o)
	}
	if o.withoutOwner {
		switch {
		case c.in.UID == "":
			return errors.New("apply without an owner: the Instance has no UID to mark the object with")
		case hasOwner(obj, c.in.UID):
			return errors.New("apply without an owner: the object sets an owner reference to the Instance")
		}
	}

	gvk, err := freshObjectKind("Apply", obj, c.client.Scheme())
	if err != nil {
		return err
	}

	live, err := readMetadata(c.ctx, c.apiReader, gvk, obj)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return err
	case !manages(c.in, live):
		return &ResourceNotControlledError{
			GroupVersionKind: gvk,
			Namespace:        obj.GetNamespace(),
			Name:             obj.GetName(),
			Controller:       metav1.GetControllerOf(live),
			instanceName:     c.in.Name,
			unownedFor:       unownedFor(live),
		}
	}

	if !o.withoutOwner {
		if err := controllerutil.SetControllerReference(c.in, obj, c.client.Scheme()); err != nil {
			return fmt.Errorf("failed to set owner: %w", err)
		}
		return serverSideApply(c.ctx, c.client, "provider-"+c.providerName, obj)
	}

	markUnowned(obj, c.in.UID)
	if err := serverSideApply(c.ctx, c.client, "provider-"+c.providerName, obj); err != nil {
		return err
	}
	// Leaving out the owner reference removes it only if Apply's field
	// manager added it. The mark is applied first, so that the Instance
	// still manages the object if removing the reference fails.
	if live == nil || !hasOwner(live, c.in.UID) {
		return nil
	}
	return releaseOwner(c.ctx, c.client, c.apiReader, gvk, obj, c.in.UID)
}

// ApplyOption changes how Context.Apply writes an object.
type ApplyOption func(*applyOptions)

type applyOptions struct {
	withoutOwner bool
}

// WithoutOwner makes Apply write obj as an object the Instance manages but
// does not own: Apply adds no owner reference, so the object is not deleted
// with the Instance, and the provider deletes or keeps it in Cleanup. Use it
// for an object the garbage collector must not delete with the Instance,
// such as an engine cluster whose volumes a foreground deletion would
// otherwise take with it before Cleanup can keep them.
//
// Instead of the owner reference, Apply sets the InstanceUIDAnnotation of
// obj to the Instance's UID, and accepts an existing object only when it is
// controlled by the Instance, or has no controller and carries that
// annotation with the Instance's UID. So, as without the option, Apply never
// takes over an object created outside the Instance, nor one left by an
// earlier Instance of the same name, whose UID differs.
//
// Apply with and without WithoutOwner write the same object in turn: an
// Apply with the option removes every owner reference to the Instance the
// object has, the one an Apply without it added included, and an Apply
// without it makes the Instance the controller owner of an object an Apply
// with it created, and removes the annotation. obj must not set an owner
// reference to the Instance itself.
//
// WatchOwned does not see an object without an owner reference: map events
// of its kind to the Instance with WatchExternal, by InstanceLabel for
// example.
func WithoutOwner() ApplyOption {
	return func(o *applyOptions) {
		o.withoutOwner = true
	}
}

// InstanceUIDAnnotation holds the UID of the Instance that Apply with
// WithoutOwner manages an object for. Apply and Apply with WithoutOwner
// accept an existing object without a controller only when it holds the
// UID of the Instance applying it. To hand an object over to an Instance
// without making the Instance its owner, set it to the Instance's
// metadata.uid.
const InstanceUIDAnnotation = "core.openeverest.io/instance-uid"

// manages reports whether in manages live: in is live's controller owner, or
// live has no controller and is marked for in.
func manages(in *oecorev1.Instance, live metav1.Object) bool {
	if metav1.IsControlledBy(live, in) {
		return true
	}
	uid, marked := live.GetAnnotations()[InstanceUIDAnnotation]
	return marked && in.UID != "" && types.UID(uid) == in.UID && metav1.GetControllerOf(live) == nil
}

// hasOwner reports whether obj has an owner reference to uid.
func hasOwner(obj metav1.Object, uid types.UID) bool {
	return slices.ContainsFunc(obj.GetOwnerReferences(), func(ref metav1.OwnerReference) bool {
		return ref.UID == uid
	})
}

// releaseOwner removes the owner references to uid that the object obj names
// has, such as one someone else added, which an apply that leaves them out
// does not remove. The patch carries the resourceVersion it read, so it fails
// rather than overwrite owner references that changed since.
func releaseOwner(ctx context.Context, cl client.Client, r client.Reader, gvk schema.GroupVersionKind, obj client.Object, uid types.UID) error {
	live, err := readMetadata(ctx, r, gvk, obj)
	if err != nil {
		return err
	}
	refs := live.GetOwnerReferences()
	kept := slices.DeleteFunc(slices.Clone(refs), func(ref metav1.OwnerReference) bool { return ref.UID == uid })
	if len(kept) == len(refs) {
		return nil
	}

	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"resourceVersion": live.GetResourceVersion(),
		"ownerReferences": kept,
	}})
	if err != nil {
		return fmt.Errorf("failed to build the patch removing the owner reference: %w", err)
	}
	// Unstructured, as in readMetadata, for a kind the fake client's scheme
	// lacks.
	target := &unstructured.Unstructured{}
	target.SetGroupVersionKind(gvk)
	target.SetNamespace(obj.GetNamespace())
	target.SetName(obj.GetName())
	if err := cl.Patch(ctx, target, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("failed to remove the owner reference to the Instance from %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
	}

	return nil
}

// markUnowned marks obj as managed by the Instance with the given UID.
func markUnowned(obj client.Object, uid types.UID) {
	annotations := maps.Clone(obj.GetAnnotations())
	if annotations == nil {
		annotations = make(map[string]string, 1)
	}
	annotations[InstanceUIDAnnotation] = string(uid)
	obj.SetAnnotations(annotations)
}

// unownedFor returns the UID live is marked as managed for when it has no
// controller.
func unownedFor(live metav1.Object) types.UID {
	if metav1.GetControllerOf(live) != nil {
		return ""
	}
	return types.UID(live.GetAnnotations()[InstanceUIDAnnotation])
}

// ApplyShared server-side applies the fields obj sets to an object that
// someone else created and keeps, typically the engine operator: a key in a
// Secret the operator generates, for example. Apply every object the
// provider creates itself with Apply.
//
// ApplyShared neither requires nor adds an owner reference, so the object is
// not deleted with the Instance unless the Instance already owned it: an
// owner reference to the Instance the object has is kept, and so is the
// InstanceUIDAnnotation of an object Apply with WithoutOwner manages for the
// Instance. ApplyShared never creates the object. When obj does not exist it
// returns an error for which apierrors.IsNotFound is true, so the provider
// can wait for the object, for example with WaitFor.
//
// It applies with Apply's field manager and forces ownership of the fields
// obj sets, and Apply's rules hold: fields you stop setting are removed, and
// fields someone else set are left alone. Like Apply, it reads the object's
// metadata from the API server first, which needs get permission on its
// kind.
func (c *Context) ApplyShared(obj client.Object) error {
	gvk, err := freshObjectKind("ApplyShared", obj, c.client.Scheme())
	if err != nil {
		return err
	}

	live, err := readMetadata(c.ctx, c.apiReader, gvk, obj)
	if err != nil {
		return err
	}
	// The field manager owns an owner reference, or the mark of WithoutOwner,
	// it applied before, which leaving it out would remove.
	keepOwnerReference(obj, live, c.in.UID)
	keepMark(obj, live, c.in.UID)

	return serverSideApply(c.ctx, c.client, "provider-"+c.providerName, obj)
}

// ResourceNotControlledError is returned by Apply when the object exists and
// the Instance does not manage it: the Instance is not its controller owner,
// and the object is not one Apply with WithoutOwner manages for it. Apply
// changes nothing then. The runtime reports the error on the Instance's
// Synced condition with reason ResourceNotControlled; see Apply for how to
// hand the object over.
type ResourceNotControlledError struct {
	// GroupVersionKind, Namespace and Name identify the object.
	GroupVersionKind schema.GroupVersionKind
	Namespace        string
	Name             string
	// Controller is the object's controller owner reference, nil when it has
	// none.
	Controller *metav1.OwnerReference

	// instanceName is the name of the Instance that called Apply.
	instanceName string
	// unownedFor is the UID of the other Instance an object without a
	// controller is marked for, if any (see WithoutOwner).
	unownedFor types.UID
}

func (e *ResourceNotControlledError) Error() string {
	object := fmt.Sprintf("%s %s/%s", e.GroupVersionKind.Kind, e.Namespace, e.Name)
	if e.Controller == nil {
		if e.unownedFor != "" {
			return fmt.Sprintf("%s exists and is managed without an owner for another Instance (uid %s), not for this Instance", object, e.unownedFor)
		}
		return object + " exists and this Instance does not control it; to hand it over, make the Instance its controller owner"
	}

	// An Instance deleted and recreated under the same name before the
	// garbage collector removed what it controlled: the names match, the
	// UIDs do not, so name the UID to tell the two Instances apart.
	if e.Controller.APIVersion == oecorev1.GroupVersion.String() && e.Controller.Kind == "Instance" &&
		e.Controller.Name == e.instanceName {
		return fmt.Sprintf("%s exists and is controlled by an earlier Instance %s (uid %s), not by this Instance", object, e.Controller.Name, e.Controller.UID)
	}

	return fmt.Sprintf("%s exists and is controlled by %s %s, not by this Instance", object, e.Controller.Kind, e.Controller.Name)
}

// freshObjectKind checks that obj was freshly built, and sets and returns its
// GroupVersionKind.
func freshObjectKind(method string, obj client.Object, scheme *runtime.Scheme) (schema.GroupVersionKind, error) {
	// A Get result carries every field the operator wrote; force-applying it
	// would claim them all and fight the operator on each reconcile.
	if len(obj.GetManagedFields()) > 0 || obj.GetResourceVersion() != "" {
		return schema.GroupVersionKind{}, fmt.Errorf("%s expects a freshly built object; read state with Get, build desired state separately", method)
	}

	gvk, err := apiutil.GVKForObject(obj, scheme)
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("failed to resolve GVK for apply: %w", err)
	}
	obj.GetObjectKind().SetGroupVersionKind(gvk)

	return gvk, nil
}

// readMetadata reads the metadata of the object obj names.
func readMetadata(ctx context.Context, r client.Reader, gvk schema.GroupVersionKind, obj client.Object) (*metav1.PartialObjectMetadata, error) {
	key := client.ObjectKeyFromObject(obj)
	failed := func(err error) error {
		return fmt.Errorf("failed to read %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
	}

	// An unstructured object is read whole. Given a PartialObjectMetadata
	// of a kind its scheme lacks, the controller-runtime fake client
	// registers the kind as PartialObjectMetadata, and from then on keeps
	// only the metadata of the objects of that kind it stores, so provider
	// unit tests lost the spec Apply wrote.
	if _, ok := obj.(runtime.Unstructured); ok {
		whole := &unstructured.Unstructured{}
		whole.SetGroupVersionKind(gvk)
		if err := r.Get(ctx, key, whole); err != nil {
			return nil, failed(err)
		}
		live := meta.AsPartialObjectMetadata(whole)
		live.SetGroupVersionKind(gvk)
		return live, nil
	}

	live := &metav1.PartialObjectMetadata{}
	live.SetGroupVersionKind(gvk)
	if err := r.Get(ctx, key, live); err != nil {
		return nil, failed(err)
	}

	return live, nil
}

// keepOwnerReference adds to obj the owner reference to uid that live has,
// unless obj sets one itself.
func keepOwnerReference(obj client.Object, live metav1.Object, uid types.UID) {
	refs := obj.GetOwnerReferences()
	if hasOwner(obj, uid) {
		return
	}
	for _, ref := range live.GetOwnerReferences() {
		if ref.UID == uid {
			obj.SetOwnerReferences(append(refs, ref))
			return
		}
	}
}

// keepMark adds to obj the InstanceUIDAnnotation live holds when it holds uid,
// unless obj sets the annotation itself.
func keepMark(obj client.Object, live metav1.Object, uid types.UID) {
	if _, set := obj.GetAnnotations()[InstanceUIDAnnotation]; set || uid == "" {
		return
	}
	if live.GetAnnotations()[InstanceUIDAnnotation] == string(uid) {
		markUnowned(obj, uid)
	}
}

// serverSideApply applies obj, without its status, as fieldOwner.
func serverSideApply(ctx context.Context, cl client.Client, fieldOwner string, obj client.Object) error {
	// omitempty does not cover untagged fields, so nulls are pruned.
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return fmt.Errorf("failed to build apply configuration: %w", err)
	}
	delete(raw, "status")
	pruneNulls(raw)
	pruneEmptyStructs(reflect.ValueOf(obj), raw)
	return cl.Apply(ctx,
		client.ApplyConfigurationFromUnstructured(&unstructured.Unstructured{Object: raw}),
		client.FieldOwner(fieldOwner),
		client.ForceOwnership,
	)
}

// pruneNulls drops null values, recursing into objects and lists.
func pruneNulls(v any) {
	switch val := v.(type) {
	case map[string]any:
		for k, child := range val {
			if child == nil {
				delete(val, k)
				continue
			}
			pruneNulls(child)
		}
	case []any:
		for _, child := range val {
			pruneNulls(child)
		}
	}
}

// pruneEmptyStructs drops the {} ToUnstructured emits for empty non-pointer
// omitempty structs: Go cannot leave them unset, and once SSA prunes the
// children they replaced, the API server stores null, which CRDs reject.
// A non-nil pointer keeps its {} (emptyDir: {} selects a volume type).
//
// The null is kubernetes-sigs/structured-merge-diff#305; once a server-side
// fix ships, this walk becomes redundant and can go.
func pruneEmptyStructs(v reflect.Value, raw any) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return
		}
		v = v.Elem()
	}
	// Custom marshalers (Quantity, Time, RawExtension) decide their own shape.
	if !v.IsValid() || value.TypeReflectEntryOf(v.Type()).CanConvertToUnstructured() {
		return
	}

	switch r := raw.(type) {
	case map[string]any:
		if v.Kind() == reflect.Struct {
			pruneStructFields(v, r)
			return
		}
		pruneMapValues(v, r)
	case []any:
		if (v.Kind() == reflect.Slice || v.Kind() == reflect.Array) && v.Len() == len(r) {
			for i := range r {
				pruneEmptyStructs(v.Index(i), r[i])
			}
		}
	}
}

func pruneStructFields(v reflect.Value, m map[string]any) {
	for i := range v.NumField() {
		field := v.Type().Field(i)
		name, omitempty := jsonField(field)
		if name == "-" {
			continue
		}
		if name == "" {
			pruneEmptyStructs(v.Field(i), m)
			continue
		}
		child, ok := m[name]
		if !ok {
			continue
		}
		pruneEmptyStructs(v.Field(i), child)
		if childMap, isMap := child.(map[string]any); isMap && len(childMap) == 0 && omitempty && isPlainStruct(field.Type) {
			delete(m, name)
		}
	}
}

func pruneMapValues(v reflect.Value, m map[string]any) {
	if v.Kind() != reflect.Map || v.Type().Key().Kind() != reflect.String {
		return
	}
	for it := v.MapRange(); it.Next(); {
		if child, ok := m[it.Key().String()]; ok {
			pruneEmptyStructs(it.Value(), child)
		}
	}
}

func isPlainStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && !value.TypeReflectEntryOf(t).CanConvertToUnstructured()
}

// jsonField returns a field's key as runtime.DefaultUnstructuredConverter
// names it ("" when inlined) and whether it is tagged omitempty.
func jsonField(f reflect.StructField) (string, bool) {
	name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "" && !f.Anonymous {
		name = f.Name
	}
	return name, slices.Contains(strings.Split(opts, ","), "omitempty")
}

// Get retrieves a resource by name (in the instance's namespace).
func (c *Context) Get(obj client.Object, name string) error {
	return c.client.Get(c.ctx, client.ObjectKey{
		Namespace: c.in.Namespace,
		Name:      name,
	}, obj)
}

// Exists checks if a resource exists.
func (c *Context) Exists(obj client.Object, name string) (bool, error) {
	err := c.Get(obj, name)
	if err != nil {
		if client.IgnoreNotFound(err) != nil {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

// Delete removes a resource.
func (c *Context) Delete(obj client.Object) error {
	err := c.client.Delete(c.ctx, obj)
	return client.IgnoreNotFound(err)
}

// List retrieves resources matching optional filters.
func (c *Context) List(list client.ObjectList, opts ...client.ListOption) error {
	allOpts := append([]client.ListOption{client.InNamespace(c.in.Namespace)}, opts...)
	return c.client.List(c.ctx, list, allOpts...)
}

// =============================================================================
// HELPER METHODS
// =============================================================================

// managedBy is the app.kubernetes.io/managed-by value of the objects the
// runtime creates. It is informational: nothing selects by it.
const managedBy = "openeverest"

// ObjectMeta returns a pre-configured ObjectMeta for creating resources. It
// labels the object with InstanceLabel, not app.kubernetes.io/instance: Helm
// sets that label to the release name and Argo CD tracks Applications by it,
// so an object created at runtime that carries it with the Instance's name
// looks like part of an Application named after the database.
func (c *Context) ObjectMeta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: c.Namespace(),
		Labels: map[string]string{
			"app.kubernetes.io/managed-by": managedBy,
			InstanceLabel:                  c.Name(),
			contract.ProviderLabel:         c.providerName,
		},
	}
}

// DecodeTopologyParameters unmarshals the topology parameters into the
// provided struct. The target should be a pointer to the expected type.
// Returns an error if the parameters are nil, empty, or unmarshaling fails.
//
// Example:
//
//	var params psmdbspec.ShardedTopologyParameters
//	if err := c.DecodeTopologyParameters(&params); err != nil {
//	    // handle error or use defaults
//	}
func (c *Context) DecodeTopologyParameters(target any) error {
	topologyParams := c.in.GetTopologyParameters()
	if topologyParams == nil || topologyParams.Raw == nil {
		return fmt.Errorf("topology parameters not set")
	}
	return json.Unmarshal(topologyParams.Raw, target)
}

// DecodeParameters unmarshals the provider-level parameters
// (Instance.spec.parameters) into the provided struct. The target should be
// a pointer to the expected type. Returns an error if the parameters are
// nil, empty, or unmarshaling fails.
//
// Example:
//
//	var params psmdbspec.Parameters
//	if err := c.DecodeParameters(&params); err != nil {
//	    // handle error or use defaults
//	}
func (c *Context) DecodeParameters(target any) error {
	params := c.in.Spec.Parameters
	if params == nil || params.Raw == nil {
		return fmt.Errorf("parameters not set")
	}
	return json.Unmarshal(params.Raw, target)
}

// DecodeComponentParameters unmarshals a component's parameters into the
// provided struct. The target should be a pointer to the expected type.
// Returns an error if the parameters are nil, empty, or unmarshaling fails.
//
// Example:
//
//	engine := c.wl.Spec.Components["engine"]
//	var params psmdbspec.MongodParameters
//	if err := c.DecodeComponentParameters(engine, &params); err != nil {
//	    // handle error or use defaults
//	}
func (c *Context) DecodeComponentParameters(component oecorev1.ComponentSpec, target any) error {
	if component.Parameters == nil || component.Parameters.Raw == nil {
		return fmt.Errorf("component parameters not set")
	}
	return json.Unmarshal(component.Parameters.Raw, target)
}

// TryDecodeTopologyParameters attempts to decode topology parameters,
// returning false if not set. This is a convenience method that doesn't
// return an error for missing parameters.
//
// Example:
//
//	var params psmdbspec.ShardedTopologyParameters
//	if c.TryDecodeTopologyParameters(&params) {
//	    numShards = params.NumShards
//	} else {
//	    numShards = 2 // default
//	}
func (c *Context) TryDecodeTopologyParameters(target any) bool {
	err := c.DecodeTopologyParameters(target)
	return err == nil
}

// TryDecodeParameters attempts to decode provider-level parameters, returning false if not set.
func (c *Context) TryDecodeParameters(target any) bool {
	err := c.DecodeParameters(target)
	return err == nil
}

// TryDecodeComponentParameters attempts to decode component parameters, returning false if not set.
func (c *Context) TryDecodeComponentParameters(component oecorev1.ComponentSpec, target any) bool {
	err := c.DecodeComponentParameters(component, target)
	return err == nil
}

// =============================================================================
// CONNECTION DETAILS
// =============================================================================

// ConnectionSecretSuffix is appended to the Instance name to form the
// auto-generated connection Secret name.
const ConnectionSecretSuffix = "-conn"

// +openapi:export=InstanceConnectionDetails
// ConnectionDetails holds the typed connection details for a database instance.
// These are written by the provider-runtime reconciler to a Kubernetes Secret
// and later read back by the API server to serve the connection endpoint.
// They follow the Service Binding well-known keys where applicable.
type ConnectionDetails struct {
	// Type is the type of database (e.g., mongodb, postgresql, mysql)
	// +optional
	Type string `json:"type,omitempty"`
	// Provider is the name of the Provider that manages this instance, as in
	// the Instance's spec.providerRef.name. The provider-runtime reconciler
	// writes it; a value set by the provider is replaced.
	// +optional
	Provider string `json:"provider,omitempty"`
	// Host is the hostname or IP address to connect to
	// +optional
	Host string `json:"host,omitempty"`
	// Port is the port number to connect to
	// +optional
	Port string `json:"port,omitempty"`
	// Username is the username for authentication
	// +optional
	Username string `json:"username,omitempty"`
	// Password is the password for authentication
	// +optional
	Password string `json:"password,omitempty"`
	// URI is a pre-built connection URI
	// +optional
	URI string `json:"uri,omitempty"`
	// AdditionalProperties holds additional provider-specific connection details
	// +optional
	AdditionalProperties map[string]string `json:"-"`
}

// IsEmpty reports whether no connection details have been set.
func (cd ConnectionDetails) IsEmpty() bool {
	return cd.Type == "" && cd.Provider == "" && cd.Host == "" && cd.Port == "" &&
		cd.Username == "" && cd.Password == "" && cd.URI == "" &&
		len(cd.AdditionalProperties) == 0
}

// ToSecretData converts the typed struct to the map[string][]byte format
// required by corev1.Secret.Data. Named fields and AdditionalProperties are merged;
// named fields take precedence over any matching AdditionalProperties key.
func (cd ConnectionDetails) ToSecretData() map[string][]byte {
	data := make(map[string][]byte, 7+len(cd.AdditionalProperties))
	for k, v := range cd.AdditionalProperties {
		data[k] = []byte(v)
	}
	if cd.Type != "" {
		data["type"] = []byte(cd.Type)
	}
	if cd.Provider != "" {
		data["provider"] = []byte(cd.Provider)
	}
	if cd.Host != "" {
		data["host"] = []byte(cd.Host)
	}
	if cd.Port != "" {
		data["port"] = []byte(cd.Port)
	}
	if cd.Username != "" {
		data["username"] = []byte(cd.Username)
	}
	if cd.Password != "" {
		data["password"] = []byte(cd.Password)
	}
	if cd.URI != "" {
		data["uri"] = []byte(cd.URI)
	}
	return data
}

// =============================================================================
// STATUS TYPES
// =============================================================================

// Availability says whether clients can connect to the engine, as far as the
// provider can tell.
type Availability string

const (
	// AvailabilityUnreported is the zero value: the provider does not say.
	// The runtime then assumes the engine is available when the provider
	// reports it converged, unavailable until it has first been available,
	// and unknown otherwise, so a provider never claims an outage it cannot
	// see.
	AvailabilityUnreported Availability = ""
	// Available means the published endpoint serves the engine's normal
	// requests: for a database, reads and writes of all its data.
	Available Availability = "True"
	// Unavailable means it does not.
	Unavailable Availability = "False"
	// AvailabilityUnknown means the provider looked and cannot tell.
	AvailabilityUnknown Availability = "Unknown"
)

// Operation is a long-running operation in progress, such as a restore or an
// upgrade. Type is the Instance condition that reports it
// (oecorev1.ConditionRestoring, ConditionUpgrading, ConditionStorageResizing).
// Whether clients can connect meanwhile is reported through Status.Available,
// not here.
type Operation struct {
	Type    string
	Reason  string
	Message string
}

// Problem is something wrong with the engine that the provider can name.
// Reason is CamelCase and becomes the status word users see; Message is one
// sentence they can act on.
//
// A problem is expected to clear by itself unless Terminal is set: the
// runtime warns at once and reports the Instance as stalled only once the
// problem has outlasted its deadline. Set Terminal only when nothing but a
// person can resolve it, typically because the engine cannot do what the spec
// asks. A terminal problem stalls the Instance at once.
type Problem struct {
	Reason   string
	Message  string
	Terminal bool
}

// Status is what a provider observes about the engine. It reports facts; the
// runtime derives the Instance's phase, conditions and status word from them
// the same way for every provider.
type Status struct {
	// Converged is true when the engine runs what the Instance asks for and
	// the provider has nothing left to do.
	Converged bool
	// Stopped reports that the engine has stopped. Providers set it only
	// after the stop is observable.
	Stopped bool
	// Message says what the provider is waiting for while not converged.
	Message string
	// Available says whether clients can connect. Leave it unset if the
	// provider cannot tell.
	Available Availability
	// AvailableReason and AvailableMessage explain an Unavailable or unknown
	// answer, for example which shard has no primary.
	AvailableReason  string
	AvailableMessage string
	// ConnectionDetails is how clients connect. The runtime publishes it.
	ConnectionDetails ConnectionDetails
	// Operations lists the long operations in progress. Name every operation
	// that can take long: an unnamed wait is subject to the progress deadline.
	Operations []Operation
	// Problems lists what is wrong with the engine.
	Problems []Problem
	// DesiredReplicas lists, per component, how many pods it will have once
	// the current spec has converged. Set it with WithDesiredReplicas.
	DesiredReplicas []ComponentReplicas
	// StorageSizes lists, per component, the size its volumes have. Set it
	// with WithStorageSize.
	StorageSizes []ComponentStorageSize
}

// ComponentReplicas is the number of pods a component will have once the
// current spec has converged.
type ComponentReplicas struct {
	// Component is a key of the Instance's spec.components.
	Component string
	// Desired is the number of pods.
	Desired int32
}

// ComponentStorageSize is the size a component's volumes have.
type ComponentStorageSize struct {
	// Component is a key of the Instance's spec.components.
	Component string
	// Size is the smallest size across the component's volumes.
	Size resource.Quantity
}

// WithAvailable reports whether clients can connect.
func (s Status) WithAvailable(a Availability) Status {
	s.Available = a
	return s
}

// WithUnavailable reports that clients cannot connect, and why.
func (s Status) WithUnavailable(reason, message string) Status {
	s.Available = Unavailable
	s.AvailableReason = reason
	s.AvailableMessage = message
	return s
}

// The With... methods take and return a Status by value. They append to a
// clipped copy of each list, so two statuses built from one base never share
// the entries either adds.

// WithOperation adds a long operation in progress.
func (s Status) WithOperation(conditionType, reason, message string) Status {
	s.Operations = append(slices.Clip(s.Operations), Operation{Type: conditionType, Reason: reason, Message: message})
	return s
}

// WithProblem adds a problem that is expected to clear by itself.
func (s Status) WithProblem(reason, message string) Status {
	s.Problems = append(slices.Clip(s.Problems), Problem{Reason: reason, Message: message})
	return s
}

// WithTerminalProblem adds a problem nothing but a person can resolve.
func (s Status) WithTerminalProblem(reason, message string) Status {
	s.Problems = append(slices.Clip(s.Problems), Problem{Reason: reason, Message: message, Terminal: true})
	return s
}

// WithDesiredReplicas reports how many pods a component will have once the
// current spec has converged: what the provider applies, with its defaults,
// summed over the groups the component spans, such as the replica sets of
// every shard. A later call for the same component replaces the earlier
// one. Clients show the component's ready pods against this number, and fall
// back to the pods that exist when it isn't reported.
func (s Status) WithDesiredReplicas(component string, desired int32) Status {
	s.DesiredReplicas = append(
		slices.DeleteFunc(slices.Clone(s.DesiredReplicas), func(r ComponentReplicas) bool { return r.Component == component }),
		ComponentReplicas{Component: component, Desired: desired},
	)
	return s
}

// WithStorageSize reports the size a component's volumes have: the smallest
// across its pods, since a resize can be partly done. ProvisionedStorageSize
// computes it from the component's PersistentVolumeClaims. A later call for
// the same component replaces the earlier one. The runtime publishes it as
// status.components[].storage.size, which clients pre-fill a missing spec
// size from and check shrinks against. Report it from every Status call: a
// component it is missing from has no size in status once the provider has
// been asked, and a size that is not positive is ignored.
func (s Status) WithStorageSize(component string, size resource.Quantity) Status {
	s.StorageSizes = append(
		slices.DeleteFunc(slices.Clone(s.StorageSizes), func(c ComponentStorageSize) bool { return c.Component == component }),
		ComponentStorageSize{Component: component, Size: size},
	)
	return s
}

// =============================================================================
// STATUS HELPER FUNCTIONS
// =============================================================================
//
// These functions are the primary way for providers to report what they
// observe from their Status() method. A provider that knows only "not ready
// yet, ready, broken" needs Progressing, Ready and Failed. One that knows more
// adds facts with the With... methods:
//
//	return controller.Progressing("rolling out").
//		WithAvailable(controller.Available).
//		WithOperation(oecorev1.ConditionUpgrading, "MinorVersionRolling", "1 of 3 pods updated"), nil

// Ready returns a status indicating the engine runs what the Instance asks
// for. Use ReadyWithConnectionDetails when connection information is
// available.
func Ready() Status {
	return Status{Converged: true}
}

// ReadyWithConnectionDetails returns a converged status with connection details.
// The reconciler writes these details to an auto-generated Secret.
//
// Providers should populate the well-known fields so the API server can expose
// them generically without any provider-specific logic.
//
// Providers need not set Provider: the reconciler writes the Secret's
// "provider" entry as the Provider name (the Instance's spec.providerRef.name),
// replacing any value set in Provider or AdditionalProperties, so the entry
// names the Provider the same way for every provider.
//
// Example:
//
//	return controller.ReadyWithConnectionDetails(controller.ConnectionDetails{
//		Type:     "mongodb",
//		Host:     host,
//		Port:     "27017",
//		Username: user,
//		Password: pass,
//		URI:      uri,
//	})
func ReadyWithConnectionDetails(details ConnectionDetails) Status {
	return Status{
		Converged:         true,
		ConnectionDetails: details,
	}
}

// Progressing returns a status indicating the engine has not converged yet
// and nothing is wrong. The message says what the provider is waiting for.
func Progressing(message string) Status {
	return Status{Message: message}
}

// Restoring returns a status indicating a restore is running. Clients cannot
// connect while data is loaded, unless the provider says otherwise.
func Restoring(message string) Status {
	return Progressing(message).
		WithOperation(oecorev1.ConditionRestoring, oecorev1.ConditionRestoring, message)
}

// Failed returns a status indicating something is wrong with the engine and
// the provider cannot name it. Prefer Progressing(...).WithProblem(reason,
// message), which gives users a status word they can search for.
func Failed(message string) Status {
	return Progressing(message).WithProblem(oecorev1.ReasonEngineError, message)
}

// =============================================================================
// STATUS HELPER FUNCTIONS — deprecated
// =============================================================================
//
// These helpers named a phase. The phase is now derived by the runtime, so
// they all mean "not converged yet" and are kept only so that providers keep
// compiling.

// Pending is Progressing.
//
// Deprecated: use Progressing.
func Pending(message string) Status { return Progressing(message) }

// Provisioning is Progressing.
//
// Deprecated: use Progressing.
func Provisioning(message string) Status { return Progressing(message) }

// Initializing is Progressing.
//
// Deprecated: use Progressing.
func Initializing(message string) Status { return Progressing(message) }

// Updating is Progressing.
//
// Deprecated: use Progressing, with WithOperation when the update has a name.
func Updating(message string) Status { return Progressing(message) }

// Suspending is Progressing.
//
// Deprecated: use Progressing.
func Suspending(message string) Status { return Progressing(message) }

// Suspended reports an engine that stopped outside OpenEverest.
//
// Deprecated: use Progressing with a problem, or Stopped for a requested stop.
func Suspended() Status {
	return Progressing("the engine is stopped").
		WithUnavailable("Stopped", "the engine is stopped").
		WithProblem("StoppedOutsideOpenEverest", "the engine was stopped outside OpenEverest")
}

// Resuming is Progressing.
//
// Deprecated: use Progressing.
func Resuming(message string) Status { return Progressing(message) }

// =============================================================================
// LIFECYCLE STATUS HELPERS
// =============================================================================

// Stopping reports that the provider is stopping the engine.
func Stopping(message string) Status {
	return Progressing(message)
}

// Stopped reports an engine that has stopped as requested.
func Stopped() Status {
	return Status{
		Converged:        true,
		Stopped:          true,
		Message:          "the engine is stopped",
		Available:        Unavailable,
		AvailableReason:  oecorev1.ReasonStopped,
		AvailableMessage: "the engine is stopped",
	}
}

// Starting reports that the provider is starting the engine.
func Starting(message string) Status {
	return Progressing(message)
}

// =============================================================================
// WAIT HELPERS
// =============================================================================

// WaitError signals that a step is waiting for something.
type WaitError struct {
	Reason   string
	Duration time.Duration
}

// =============================================================================
// BACKUP CONFIG ERROR
// =============================================================================

// BackupConfigError is returned from Sync when backup configuration (storage
// resolution, schedule translation, PITR wiring) fails but the engine itself
// is otherwise healthy. The runtime reports it on the BackupConfigured
// condition, as a problem that may clear by itself: the Instance is not Ready
// and shows Reason as its status word, while its availability is left as it
// was, so operators can see that the database is running but backups need
// attention.
//
// Usage inside Sync:
//
//	if err := buildBackupSpec(c); err != nil {
//	    return &controller.BackupConfigError{Reason: "StorageNotFound", Message: err.Error()}
//	}
type BackupConfigError struct {
	// Reason is a short CamelCase identifier (used as the condition reason).
	Reason string
	// Message is a human-readable description of the problem.
	Message string
}

func (e *BackupConfigError) Error() string {
	return e.Message
}

// AsBackupConfigError extracts a *BackupConfigError from err (including wrapped
// errors), returning nil if err is not a BackupConfigError.
func AsBackupConfigError(err error) *BackupConfigError {
	var bce *BackupConfigError
	if errors.As(err, &bce) {
		return bce
	}
	return nil
}

// DataSourceConfigError is returned from Sync when the initial-seeding
// preconditions cannot be met (e.g., the source Instance's credentials secret
// has been deleted). The runtime reports it on the DataSourceReady condition,
// as a problem with Reason as the Instance's status word, so operators can
// see that seeding requires manual intervention.
//
// Usage inside Sync:
//
//	if err := ensureDataSourceCredentials(c, secretName); err != nil {
//	    return &controller.DataSourceConfigError{Reason: "SourceSecretNotFound", Message: err.Error()}
//	}
type DataSourceConfigError struct {
	// Reason is a short CamelCase identifier (used as the condition reason).
	Reason string
	// Message is a human-readable description of the problem.
	Message string
}

func (e *DataSourceConfigError) Error() string {
	return e.Message
}

// AsDataSourceConfigError extracts a *DataSourceConfigError from err
// (including wrapped errors), returning nil if err is not one.
func AsDataSourceConfigError(err error) *DataSourceConfigError {
	var dse *DataSourceConfigError
	if errors.As(err, &dse) {
		return dse
	}
	return nil
}

func (e *WaitError) Error() string {
	return fmt.Sprintf("waiting: %s", e.Reason)
}

// IsWaitError checks if an error is a WaitError.
func IsWaitError(err error) bool {
	_, ok := err.(*WaitError)
	return ok
}

// GetWaitDuration returns the wait duration from a WaitError.
func GetWaitDuration(err error) time.Duration {
	if we, ok := err.(*WaitError); ok {
		return we.Duration
	}
	return 10 * time.Second
}

// WaitFor returns an error indicating the step should be retried.
func WaitFor(reason string) error {
	return &WaitError{Reason: reason, Duration: 10 * time.Second}
}

// WaitForDuration returns an error indicating retry after a specific duration.
func WaitForDuration(reason string, d time.Duration) error {
	return &WaitError{Reason: reason, Duration: d}
}

// =============================================================================
// BACKUP / RESTORE HELPERS
// =============================================================================

// BackupClass fetches a BackupClass by name (cluster-scoped).
func (c *Context) BackupClass(name string) (*backupv1.BackupClass, error) {
	bc := &backupv1.BackupClass{}
	if err := c.client.Get(c.ctx, client.ObjectKey{Name: name}, bc); err != nil {
		return nil, fmt.Errorf("failed to get BackupClass %q: %w", name, err)
	}
	return bc, nil
}

// BackupClassForInstance fetches the BackupClass referenced by
// Instance.spec.backup.classRef, if any. Returns (nil, nil) when the Instance
// has no backup configuration.
func (c *Context) BackupClassForInstance() (*backupv1.BackupClass, error) {
	if c.in == nil || c.in.Spec.Backup == nil || c.in.Spec.Backup.ClassRef.Name == "" {
		return nil, nil
	}
	return c.BackupClass(c.in.Spec.Backup.ClassRef.Name)
}

// BackupClassLimits returns the limits declared by the BackupClass referenced
// by the Instance, or nil when the class is not ProviderManaged, has no limits
// set, or the Instance has no backup configuration. The returned pointer
// aliases the BackupClass; callers must not mutate it.
func (c *Context) BackupClassLimits() (*backupv1.BackupClassLimits, error) {
	bc, err := c.BackupClassForInstance()
	if err != nil || bc == nil {
		return nil, err
	}
	if bc.Spec.ProviderManaged == nil {
		return nil, nil
	}
	return bc.Spec.ProviderManaged.Limits, nil
}

// PITRParametersSchema returns the typed PITR parameters schema declared by
// the BackupClass referenced by the Instance, or nil when no schema is set.
func (c *Context) PITRParametersSchema() (*apicommon.ParametersSchema, error) {
	bc, err := c.BackupClassForInstance()
	if err != nil || bc == nil {
		return nil, err
	}
	if bc.Spec.ProviderManaged == nil {
		return nil, nil
	}
	return bc.Spec.ProviderManaged.PITRParametersSchema, nil
}

// BackupStorage fetches a BackupStorage by name from the instance namespace.
func (c *Context) BackupStorage(name string) (*backupv1.BackupStorage, error) {
	bs := &backupv1.BackupStorage{}
	if err := c.client.Get(c.ctx, client.ObjectKey{Namespace: c.in.Namespace, Name: name}, bs); err != nil {
		return nil, fmt.Errorf("failed to get BackupStorage %q: %w", name, err)
	}
	return bs, nil
}

// BackupStorageCredentials returns the storage's authentication mode and the
// data of its credentials Secret, which is nil for modes without a Secret.
func (c *Context) BackupStorageCredentials(bs *backupv1.BackupStorage) (string, map[string][]byte, error) {
	mode := bs.Spec.Authentication.Mode
	ref := bs.Spec.Authentication.CredentialsSecretRef
	if ref == nil {
		return mode, nil, nil
	}
	secret := &corev1.Secret{}
	if err := c.client.Get(c.ctx, client.ObjectKey{Namespace: bs.GetNamespace(), Name: ref.Name}, secret); err != nil {
		return "", nil, fmt.Errorf("failed to get credentials secret %q: %w", ref.Name, err)
	}
	return mode, secret.Data, nil
}

// BackupStorageSettings returns what the class of a BackupStorage decodes:
// its location, its raw spec.parameters, and the data of the credentials
// Secret of its authentication mode. The runtime decodes no class; the
// provider passes them to the package of the class, such as
// backupstorageclasses/v2/s3:
//
//	st, err := c.BackupStorageSettings(bs)
//	params, creds, err := s3.DecodeStorage(s3.Location{Bucket: st.Bucket, Prefix: st.Prefix}, st.Parameters, st.AuthMode, st.Credentials)
//
// A decode error the provider passes to RejectBackupStorage is reported with
// the reason it carries.
func (c *Context) BackupStorageSettings(bs *backupv1.BackupStorage) (StorageSettings, error) {
	return ReadBackupStorage(c.ctx, c.client, bs)
}

// BackupsForInstance lists all Backup CRs in the instance namespace whose
// .spec.origin.instanceRef.name matches this Instance. Requires the field index
// ".spec.origin.instanceRef.name" on backupv1.Backup, which the runtime registers
// automatically when the provider implements BackupProvider.
func (c *Context) BackupsForInstance() ([]backupv1.Backup, error) {
	list := &backupv1.BackupList{}
	if err := c.client.List(c.ctx, list,
		client.InNamespace(c.in.Namespace),
		client.MatchingFields{IndexBackupInstanceName: c.in.Name},
	); err != nil {
		return nil, fmt.Errorf("failed to list backups for instance: %w", err)
	}
	return list.Items, nil
}

// RestoresForInstance lists all Restore CRs in the instance namespace whose
// .spec.instanceRef.name matches this Instance.
func (c *Context) RestoresForInstance() ([]backupv1.Restore, error) {
	list := &backupv1.RestoreList{}
	if err := c.client.List(c.ctx, list,
		client.InNamespace(c.in.Namespace),
		client.MatchingFields{IndexRestoreInstanceName: c.in.Name},
	); err != nil {
		return nil, fmt.Errorf("failed to list restores for instance: %w", err)
	}
	return list.Items, nil
}

// IndexBackupInstanceName is the field index path used for Backup.spec.origin.instanceRef.name.
const IndexBackupInstanceName = "spec.origin.instanceRef.name"

// IndexRestoreInstanceName is the field index path used for Restore.spec.instanceRef.name.
const IndexRestoreInstanceName = "spec.instanceRef.name"

// InstanceLabel and ComponentLabel identify the Instance and component a pod
// belongs to. See Context.PodLabels. InstanceLabel also marks every object the
// runtime creates for an Instance: see Context.ObjectMeta.
const (
	InstanceLabel  = "core.openeverest.io/instance"
	ComponentLabel = "core.openeverest.io/component"
)

// ShouldRetainBackupData returns true when the underlying backup data in the
// configured BackupStorage (e.g., the S3 object) must be preserved on
// deletion of the supplied Backup CR.
//
// Providers should call this from CleanupBackup to decide whether to invoke
// the engine's data-purge path or to merely strip protection finalizers and
// delete the operator-native backup CR. Centralizing the decision in the
// runtime lets us layer in additional inputs (e.g., BackupClass-level
// defaults) later without changing provider code.
func (c *Context) ShouldRetainBackupData(b *backupv1.Backup) bool {
	if b == nil {
		return false
	}
	return b.Spec.DeletionPolicy == backupv1.BackupDeletionPolicyRetain
}

// =============================================================================
// BACKUP / RESTORE EXECUTION STATUS
// =============================================================================

// BackupExecutionStatus is returned by BackupProvider.SyncBackup. The runtime
// reflects it onto the Backup CR's .status.
type BackupExecutionStatus struct {
	// State is the current state of the backup (Pending/Running/Succeeded/Failed/Error).
	State backupv1.BackupState
	// Message is a human-readable description of the current state.
	Message string
	// OperatorBackupRef points at the operator-native backup resource that was
	// created (e.g., PerconaServerMongoDBBackup). Optional but recommended.
	OperatorBackupRef *apicommon.TypedObjectRef
	// StartedAt is when the backup started running. Optional.
	StartedAt *metav1.Time
	// CompletedAt is when the backup completed. Optional.
	CompletedAt *metav1.Time
	// Size is the size of the backup data as reported by the engine, in
	// bytes (e.g. resource.NewQuantity(n, resource.BinarySI)). Optional.
	Size *resource.Quantity
}

// RestoreExecutionStatus is returned by BackupProvider.SyncRestore. The runtime
// reflects it onto the Restore CR's .status.
type RestoreExecutionStatus struct {
	State              backupv1.RestoreState
	Message            string
	OperatorRestoreRef *apicommon.TypedObjectRef
	StartedAt          *metav1.Time
	CompletedAt        *metav1.Time
}

// IsNotFound reports whether the error is a kubernetes "not found" error.
// Convenience wrapper so providers don't have to import apimachinery directly.
func IsNotFound(err error) bool {
	return apierrors.IsNotFound(err)
}

// =============================================================================
// BACKUP IMPORT EXECUTION STATUS
// =============================================================================

// BackupImportExecutionStatus is returned by BackupImporter.ImportBackups. The
// runtime creates the discovered Backups and reflects State/Message onto the
// BackupImport CR.
type BackupImportExecutionStatus struct {
	// Backups are the discovered restorable backups the runtime should create
	// as Backup CRs.
	Backups []*backupv1.Backup
	// State is the current state of the import. The state must be set;
	// an empty state is retried as an error. Failed and Succeeded are
	// terminal states; the runtime will not re-attempt the import.
	State backupv1.BackupImportState
	// Message is a human-readable description of the current state.
	Message string
}

// =============================================================================
// DATASOURCE HELPER — initial seeding from .spec.dataSource
// =============================================================================

// DataSourceRestoreNameSuffix is appended to the Instance name to form the
// fixed Restore CR name used for initial seeding. Keeping it deterministic
// makes the resource easy to find and prevents duplicate Restore CRs from
// being created across reconciles.
const DataSourceRestoreNameSuffix = "-datasource"

// DataSourceState classifies the progress of an initial-seeding restore.
type DataSourceState string

const (
	// DataSourceStateNone means the Instance has no .spec.dataSource.
	DataSourceStateNone DataSourceState = ""
	// DataSourceStateWaiting means the Restore has not been created yet,
	// either because the engine is not ready to be restored into or because
	// a precondition is not satisfied (e.g., source Backup missing, storage
	// mismatch, BackupClass unsupported); DataSourceStatus.Blocked tells the
	// two apart. Providers typically keep reporting a restore and let the
	// next reconcile re-evaluate.
	DataSourceStateWaiting DataSourceState = "Waiting"
	// DataSourceStateRestoring means the Restore CR exists and the
	// operator-native restore is in flight.
	DataSourceStateRestoring DataSourceState = "Restoring"
	// DataSourceStateSucceeded means the Restore reached Succeeded; the
	// Instance has been seeded.
	DataSourceStateSucceeded DataSourceState = "Succeeded"
	// DataSourceStateFailed means the Restore reached a terminal failure.
	DataSourceStateFailed DataSourceState = "Failed"
)

// DataSourceStatus is returned by Context.ReconcileDataSource and staged on
// the Context so the reconciler can flush the corresponding
// ConditionDataSourceReady onto the Instance. Providers should branch on Done
// to decide whether the engine is free to expose connection details: while
// Done is false the engine is still being seeded and should be reported as
// Restoring.
type DataSourceStatus struct {
	// Done is true when the Instance has no DataSource or when the initial
	// restore has reached a terminal state (Succeeded or Failed).
	Done bool
	// State is the current high-level state of the seeding restore.
	State DataSourceState
	// Blocked is true when seeding cannot go on until something outside the
	// engine changes, such as a source Backup that does not exist. The
	// runtime then reports ConditionDataSourceReady as False, a problem,
	// instead of Unknown, in progress.
	Blocked bool
	// Reason is the condition reason that the reconciler should publish on
	// ConditionDataSourceReady (one of the oecorev1.ReasonDataSource* values).
	Reason string
	// Message is a human-readable explanation suitable for the condition
	// message and for surfacing in `kubectl describe`.
	Message string
	// RestoreName is the name of the Restore CR the helper created, when one
	// was created. Empty when the helper short-circuited on a precondition.
	RestoreName string
}

// SetDataSourceStatus stages a DataSourceStatus on the Context. The runtime
// reconciler reads it after Sync completes and reflects the result onto the
// ConditionDataSourceReady condition. Providers do not normally call this
// directly — ReconcileDataSource does it for them.
//
// Seeding is one-shot (.spec.dataSource is immutable), so once the Instance
// records a successful seeding the staged status stays Succeeded whatever the
// provider reports: an engine that later leaves Ready is not being seeded.
func (c *Context) SetDataSourceStatus(s DataSourceStatus) {
	if seeded := c.seededDataSourceStatus(); seeded != nil {
		s = *seeded
	}
	c.dataSourceStatus = &s
}

// GetDataSourceStatus returns the most recently staged DataSourceStatus, or
// nil when none has been set. Used by the runtime reconciler.
func (c *Context) GetDataSourceStatus() *DataSourceStatus {
	return c.dataSourceStatus
}

// ReconcileDataSource implements the initial-seeding flow for
// .spec.dataSource. It is safe to call unconditionally from Sync: when the
// Instance has no DataSource, the helper returns Done=true immediately
// without creating any resources.
//
// Behaviour when DataSource is set:
//  1. Validate the source Backup (exists, Succeeded, BackupClass is
//     Compatible with the target provider in its status.providers, and the
//     target Instance has a backup storage entry that matches the source
//     Backup's storage).
//  2. Create or update a Restore CR named "{instance}-datasource", owned by
//     the Instance, with .spec.instanceRef pointing at the target Instance
//     and .spec.dataSource.backup.backupRef pointing at the source Backup.
//  3. Read back .status.state on the Restore and translate it into a
//     DataSourceStatus. The returned status is also staged on the Context so
//     the runtime reconciler can flush ConditionDataSourceReady.
//
// Done=true means the Instance is no longer being seeded — either no
// DataSource is configured, or the restore reached a terminal state
// (Succeeded or Failed). Providers should report a restore, with
// controller.Restoring, while Done is false.
//
// Once seeding has Succeeded the helper returns that result without touching
// the source or the Restore: the source Backup may since have been deleted
// (e.g. cascaded with its Instance) and the seeding Restore pruned, and neither
// un-seeds the Instance or warrants restoring it again.
func (c *Context) ReconcileDataSource() (DataSourceStatus, error) {
	ds := c.in.Spec.DataSource
	if ds == nil {
		s := DataSourceStatus{Done: true, State: DataSourceStateNone}
		c.SetDataSourceStatus(s)
		return s, nil
	}

	if seeded := c.seededDataSourceStatus(); seeded != nil {
		c.SetDataSourceStatus(*seeded)
		return *seeded, nil
	}

	// 1. Resolve the source and the read BackupClass that describes it.
	origin, waiting, err := c.resolveDataSourceOrigin(ds)
	if err != nil {
		return DataSourceStatus{}, err
	}
	if waiting != nil {
		c.SetDataSourceStatus(*waiting)
		return *waiting, nil
	}

	// 2. The resolved BackupClass must be Compatible with this Instance's
	// provider, as core publishes in its status.providers.
	bc, err := c.BackupClass(origin.classRefName)
	if err != nil {
		if apierrors.IsNotFound(err) {
			s := DataSourceStatus{
				Done:    false,
				State:   DataSourceStateWaiting,
				Blocked: true,
				Reason:  oecorev1.ReasonDataSourceClassUnsupported,
				Message: fmt.Sprintf("BackupClass %q resolved from %s not found", origin.classRefName, origin.description),
			}
			c.SetDataSourceStatus(s)
			return s, nil
		}
		return DataSourceStatus{}, fmt.Errorf("get BackupClass %q: %w", origin.classRefName, err)
	}
	v := backupclass.ProviderVerdict(bc, c.providerName)
	if v.Compatibility == apicommon.CompatibilityIncompatible {
		s := DataSourceStatus{
			Done:    true,
			State:   DataSourceStateFailed,
			Reason:  oecorev1.ReasonDataSourceClassUnsupported,
			Message: fmt.Sprintf("BackupClass %q is incompatible with provider %q: %s", bc.Name, c.providerName, backupclass.VerdictDetail(v)),
		}
		c.SetDataSourceStatus(s)
		return s, nil
	}
	if v.Compatibility == apicommon.CompatibilityPending {
		s := DataSourceStatus{
			Done:    false,
			State:   DataSourceStateWaiting,
			Reason:  oecorev1.ReasonDataSourceClassPending,
			Message: fmt.Sprintf("BackupClass %q is pending for provider %q: %s", bc.Name, c.providerName, backupclass.VerdictDetail(v)),
		}
		c.SetDataSourceStatus(s)
		return s, nil
	}
	if ds.Type == backupv1.DataSourceTypePointInTime && !bc.Spec.SupportsPITR() {
		s := DataSourceStatus{
			Done:    true,
			State:   DataSourceStateFailed,
			Reason:  oecorev1.ReasonDataSourcePITRUnsupported,
			Message: fmt.Sprintf("BackupClass %q does not support point-in-time recovery", bc.Name),
		}
		c.SetDataSourceStatus(s)
		return s, nil
	}

	// 3. Target Instance must register the same BackupStorage as the source so
	// the provider can read the data. Only enforceable when the source pins a
	// single storage; a point-in-time source named by Instance alone does not,
	// and a volume snapshot Backup names none.
	if origin.storageName != "" &&
		(c.in.Spec.Backup == nil || !hasInstanceStorage(c.in.Spec.Backup, origin.storageName)) {
		s := DataSourceStatus{
			Done:    false,
			State:   DataSourceStateWaiting,
			Blocked: true,
			Reason:  oecorev1.ReasonDataSourceStorageMismatch,
			Message: fmt.Sprintf("Instance.spec.backup.storages does not include storage %q used by %s", origin.storageName, origin.description),
		}
		c.SetDataSourceStatus(s)
		return s, nil
	}

	// 4. Create or update the Restore CR.
	restoreName := c.in.Name + DataSourceRestoreNameSuffix
	restore := &backupv1.Restore{
		ObjectMeta: metav1.ObjectMeta{
			Name:      restoreName,
			Namespace: c.in.Namespace,
		},
	}
	if _, err := controllerutil.CreateOrUpdate(c.ctx, c.client, restore, func() error {
		if restore.Labels == nil {
			restore.Labels = map[string]string{}
		}
		restore.Labels["app.kubernetes.io/managed-by"] = managedBy
		restore.Labels[InstanceLabel] = c.in.Name
		restore.Spec.InstanceRef = apicommon.ObjectRef{Name: c.in.Name}
		restore.Spec.DataSource = *ds
		return controllerutil.SetControllerReference(c.in, restore, c.client.Scheme())
	}); err != nil {
		return DataSourceStatus{}, fmt.Errorf("create or update seeding Restore %q: %w", restoreName, err)
	}

	// 5. Translate Restore status into DataSourceStatus.
	var s DataSourceStatus
	s.RestoreName = restoreName
	switch restore.Status.State {
	case backupv1.RestoreStateSucceeded:
		s.Done = true
		s.State = DataSourceStateSucceeded
		s.Reason = oecorev1.ReasonDataSourceSucceeded
		s.Message = fmt.Sprintf("Instance seeded from %s via Restore %q", origin.description, restoreName)
	case backupv1.RestoreStateFailed:
		s.Done = true
		s.State = DataSourceStateFailed
		s.Reason = oecorev1.ReasonDataSourceFailed
		s.Message = fmt.Sprintf("Restore %q failed: %s", restoreName, restore.Status.Message)
	default:
		s.Done = false
		s.State = DataSourceStateRestoring
		s.Reason = oecorev1.ReasonDataSourceRestoring
		if restore.Status.Message != "" {
			s.Message = restore.Status.Message
		} else {
			s.Message = fmt.Sprintf("Restore %q in progress (state=%q)", restoreName, restore.Status.State)
		}
	}
	c.SetDataSourceStatus(s)
	return s, nil
}

// seededDataSourceStatus returns the Succeeded status recorded on the Instance
// by an earlier reconcile, or nil when seeding has not succeeded yet.
func (c *Context) seededDataSourceStatus() *DataSourceStatus {
	cond := meta.FindStatusCondition(c.in.Status.Conditions, oecorev1.ConditionDataSourceReady)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		return nil
	}
	return &DataSourceStatus{
		Done:    true,
		State:   DataSourceStateSucceeded,
		Reason:  cond.Reason,
		Message: cond.Message,
	}
}

// dataSourceOrigin describes where a DataSource reads from: the BackupClass
// that says how the data was written (and therefore how it must be read), the
// BackupStorage it must be read from, and a human-readable description used in
// status messages.
type dataSourceOrigin struct {
	classRefName string
	storageName  string
	description  string
}

// resolveDataSourceOrigin inspects the DataSource and resolves where it reads
// from.
//
// A non-nil DataSourceStatus means the source is not usable yet and the caller
// should surface that status verbatim without progressing.
func (c *Context) resolveDataSourceOrigin(
	ds *backupv1.DataSource,
) (*dataSourceOrigin, *DataSourceStatus, error) {
	switch ds.Type {
	case backupv1.DataSourceTypeBackup:
		return c.resolveBackupOrigin(ds)
	case backupv1.DataSourceTypePointInTime:
		return c.resolvePointInTimeOrigin(ds)
	default:
		return nil, &DataSourceStatus{
			Done:    true,
			State:   DataSourceStateFailed,
			Reason:  oecorev1.ReasonDataSourceFailed,
			Message: fmt.Sprintf("unsupported dataSource type %q", ds.Type),
		}, nil
	}
}

// resolveBackupOrigin resolves a type=Backup data source: the class and storage
// come from the referenced Backup, which must exist and have Succeeded.
func (c *Context) resolveBackupOrigin(
	ds *backupv1.DataSource,
) (*dataSourceOrigin, *DataSourceStatus, error) {
	backupName := ds.Backup.BackupRef.Name
	src := &backupv1.Backup{}
	if err := c.Get(src, backupName); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, &DataSourceStatus{
				Done:    false,
				State:   DataSourceStateWaiting,
				Blocked: true,
				Reason:  oecorev1.ReasonDataSourceSourceBackupNotFound,
				Message: fmt.Sprintf("source Backup %q not found in namespace %q", backupName, c.in.Namespace),
			}, nil
		}
		return nil, nil, fmt.Errorf("get source Backup %q: %w", backupName, err)
	}

	if vErr := referents.ValidateBackupSucceeded(src); vErr != nil {
		// A backup that has not Succeeded is a state to wait in, not a
		// reconcile failure, so the validation error becomes status. One
		// that is still running finishes by itself; one that failed or is
		// being deleted never will.
		waiting := &DataSourceStatus{
			Done:  false,
			State: DataSourceStateWaiting,
			Blocked: src.Status.State == backupv1.BackupStateFailed ||
				src.Status.State == backupv1.BackupStateDeleting,
			Reason:  oecorev1.ReasonDataSourceSourceBackupNotSucceeded,
			Message: fmt.Sprintf("source Backup %q is in state %q, waiting for Succeeded", backupName, src.Status.State),
		}
		return nil, waiting, nil //nolint:nilerr // reported as status, see above
	}

	return &dataSourceOrigin{
		classRefName: src.Spec.ClassRef.Name,
		storageName:  src.Spec.StorageRef.Name,
		description:  fmt.Sprintf("Backup %q", backupName),
	}, nil, nil
}

// resolvePointInTimeOrigin resolves a type=PointInTime data source: the class
// comes from the Instance that owns the stream.
//
// A storage may hold the streams of many Instances, so seeding requires an
// explicit instanceRef -- unlike a Restore, where it defaults to the target
// Instance. A schema rule enforces this; the check is repeated for defense in
// depth on paths that bypass admission.
func (c *Context) resolvePointInTimeOrigin(
	ds *backupv1.DataSource,
) (*dataSourceOrigin, *DataSourceStatus, error) {
	src := ds.PointInTime.Source
	if src.InstanceRef == nil {
		return nil, &DataSourceStatus{
			Done:    true,
			State:   DataSourceStateFailed,
			Reason:  oecorev1.ReasonDataSourceSourceInstanceNotFound,
			Message: "spec.dataSource.pointInTime.source.instanceRef is required when seeding an Instance from a point in time",
		}, nil
	}
	instanceName := src.InstanceRef.Name

	srcInstance, waiting, err := c.sourceInstance(instanceName)
	if err != nil || waiting != nil {
		return nil, waiting, err
	}

	if srcInstance.Spec.Backup == nil || srcInstance.Spec.Backup.ClassRef.Name == "" {
		return nil, &DataSourceStatus{
			Done:    false,
			State:   DataSourceStateWaiting,
			Blocked: true,
			Reason:  oecorev1.ReasonDataSourceClassUnsupported,
			Message: fmt.Sprintf("Instance %q has no backup class configured; cannot resolve how to read its point-in-time stream", instanceName),
		}, nil
	}

	if vErr := referents.ValidatePITRStorage(ds.PointInTime, srcInstance); vErr != nil {
		// Terminal rather than a wait: requeueing cannot turn a storage that
		// is not archiving into one that is, so this is reported as status.
		failed := &DataSourceStatus{
			Done:    true,
			State:   DataSourceStateFailed,
			Reason:  oecorev1.ReasonDataSourcePITRUnsupported,
			Message: vErr.Error(),
		}
		return nil, failed, nil //nolint:nilerr // reported as status, see above
	}

	return &dataSourceOrigin{
		classRefName: srcInstance.Spec.Backup.ClassRef.Name,
		storageName:  src.StorageRef.Name,
		description:  fmt.Sprintf("point-in-time stream of Instance %q", instanceName),
	}, nil, nil
}

// sourceInstance returns the Instance owning a backup stream. The Instance
// being reconciled is returned directly when it is its own source.
func (c *Context) sourceInstance(name string) (*oecorev1.Instance, *DataSourceStatus, error) {
	if name == c.in.Name {
		return c.in, nil, nil
	}
	out := &oecorev1.Instance{}
	if err := c.Get(out, name); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, &DataSourceStatus{
				Done:    false,
				State:   DataSourceStateWaiting,
				Blocked: true,
				Reason:  oecorev1.ReasonDataSourceSourceInstanceNotFound,
				Message: fmt.Sprintf("source Instance %q not found in namespace %q", name, c.in.Namespace),
			}, nil
		}
		return nil, nil, fmt.Errorf("get source Instance %q: %w", name, err)
	}
	return out, nil, nil
}

// hasInstanceStorage reports whether the InstanceBackupSpec declares a storage
// entry referencing the BackupStorage with the supplied name.
func hasInstanceStorage(b *oecorev1.InstanceBackupSpec, name string) bool {
	if b == nil {
		return false
	}
	for _, s := range b.Storages {
		if s.StorageRef.Name == name {
			return true
		}
	}
	return false
}

// =============================================================================
// WATCH HANDLER HELPERS
// =============================================================================

// RequestsForInstancesMatching lists Instances belonging to the specified provider
// that match the given ListOptions, and returns them as reconcile.Request objects.
//
// Example usage in a watch handler:
//
//	func enqueueForSecret(providerName string) func(ctx context.Context, obj client.Object) []reconcile.Request {
//	    return func(ctx context.Context, obj client.Object) []reconcile.Request {
//	        requests, err := controller.RequestsForInstancesMatching(ctx, client, providerName,
//	            client.InNamespace(obj.GetNamespace()),
//	            client.MatchingFields{secretRefPath: obj.GetName()},
//	        )
//	        if err != nil {
//	            return []reconcile.Request{}
//	        }
//	        return requests
//	    }
//	}
func RequestsForInstancesMatching(ctx context.Context, c client.Client, providerName string, opts ...client.ListOption) ([]reconcile.Request, error) {
	// Add label selector to opts for efficient server-side filtering
	opts = append(opts, client.MatchingLabels{contract.ProviderLabel: providerName})

	list := &oecorev1.InstanceList{}
	if err := c.List(ctx, list, opts...); err != nil {
		return nil, err
	}

	// Convert to reconcile requests
	requests := make([]reconcile.Request, 0, len(list.Items))
	for _, item := range list.Items {
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      item.GetName(),
				Namespace: item.GetNamespace(),
			},
		})
	}
	return requests, nil
}

// ReconcileExternalBackupStatus validates an external Backup and
// records its state on backup.Status. An external Backup carries no live
// Instance and runs no job: it is a reference to backup data already sitting
// in a BackupStorage. The startedAt and completedAt timestamps are supplied by
// the creator on spec.origin.external and mirrored to status here. The state is
// set to Succeeded when those timestamps are present.
//
// Every execution mode shares this reconciliation of backup status; there
// is no engine specific logic to validate an external backup to set the
// state.
func ReconcileExternalBackupStatus(backup *backupv1.Backup) {
	external := backup.Spec.Origin.External
	if external == nil {
		backup.Status.State = backupv1.BackupStateFailed
		backup.Status.Message = "external backup must have spec.origin.external set"
		return
	}

	if external.StartedAt.IsZero() {
		backup.Status.State = backupv1.BackupStateFailed
		backup.Status.Message = "external backup must have a startedAt timestamp"
		return
	}

	if external.CompletedAt.IsZero() {
		backup.Status.State = backupv1.BackupStateFailed
		backup.Status.Message = "external backup must have a completedAt timestamp"
		return
	}

	backup.Status.StartedAt = external.StartedAt.DeepCopy()
	backup.Status.CompletedAt = external.CompletedAt.DeepCopy()
	backup.Status.SourceMetadata = external.SourceMetadata.DeepCopy()
	backup.Status.State = backupv1.BackupStateSucceeded
}
