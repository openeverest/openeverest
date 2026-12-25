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
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	extensionsv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/events"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// ListEvents returns the lifecycle events the caller can read.
func (h *rbacHandler) ListEvents(ctx context.Context, cluster string, namespaces []string, limit int64, continueToken string) (*eventsv1.EventList, error) {
	list, err := h.next.ListEvents(ctx, cluster, namespaces, limit, continueToken)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("ListEvents failed: %w", err), &eventsv1.EventList{}, cluster, rbac.ActionReadEvents, eventResourceNames()...)
	}
	filtered := make([]eventsv1.Event, 0, len(list.Items))
	for i := range list.Items {
		allowed, err := h.canReadEvent(ctx, cluster, &list.Items[i])
		if err != nil {
			return nil, err
		}
		if allowed {
			filtered = append(filtered, list.Items[i])
		}
	}
	list.Items = filtered
	return list, nil
}

// WatchEvents streams the lifecycle events the caller can read. Bookmark and error
// events carry no event data and are passed through.
//
// A stream outlives policy reloads, so each event is checked against the
// policy current when it arrives, not the one pinned when the stream
// opened: a revoked grant stops the events it allowed without waiting for
// the client to reconnect.
//
//nolint:ireturn // watch.Interface is the client-go streaming contract
func (h *rbacHandler) WatchEvents(
	ctx context.Context, cluster string, namespaces []string, resourceVersion string,
) (watch.Interface, error) {
	w, err := h.next.WatchEvents(ctx, cluster, namespaces, resourceVersion)
	if err != nil {
		// A watch that delivers nothing until it is stopped.
		idle := watch.NewProxyWatcher(make(chan watch.Event))
		return hideUnknownCluster[watch.Interface](ctx, h, fmt.Errorf("WatchEvents failed: %w", err), idle, cluster, rbac.ActionReadEvents, eventResourceNames()...)
	}
	return watch.Filter(w, func(in watch.Event) (watch.Event, bool) {
		ev, ok := in.Object.(*eventsv1.Event)
		if !ok || !carriesEvent(in.Type) {
			return in, true
		}
		allowed, err := h.canReadEvent(h.authorizer.Pin(ctx), cluster, ev)
		if err != nil {
			h.log.Errorf("failed to authorize a lifecycle event: %v", err)
			return in, false
		}
		return in, allowed
	}), nil
}

// carriesEvent reports whether a watch event of type t carries a lifecycle event.
// Bookmarks carry only a resourceVersion, in an otherwise empty object of the watched
// kind.
func carriesEvent(t watch.EventType) bool {
	return t == watch.Added || t == watch.Modified || t == watch.Deleted
}

// eventGrant is a permission the caller needs to read an event.
type eventGrant struct {
	resource, action, object string
}

// eventRule says how the events about one kind are authorized: grants returns
// what the caller needs on resource to read ev, or nil when nothing can.
type eventRule struct {
	resource string
	grants   func(cluster, resource string, ev *eventsv1.Event) []eventGrant
}

// eventRules maps the kinds lifecycle events are recorded for to how their
// events are authorized. Events are keyed like the objects they are about:
// backups and restores on their owning instance (spec 013 §4.2 †), every
// other kind on its own name.
//
//nolint:gochecknoglobals // immutable lookup table
var eventRules = map[schema.GroupKind]eventRule{
	{Group: corev1alpha1.GroupVersion.Group, Kind: "Instance"}:                    {rbac.ResourceInstances, ownObjectGrants},
	{Group: corev1alpha1.GroupVersion.Group, Kind: "Provider"}:                    {rbac.ResourceProviders, ownObjectGrants},
	{Group: backupv1alpha1.GroupVersion.Group, Kind: "Backup"}:                    {rbac.ResourceBackups, backupGrants},
	{Group: backupv1alpha1.GroupVersion.Group, Kind: "Restore"}:                   {rbac.ResourceRestores, owningInstanceGrants},
	{Group: backupv1alpha1.GroupVersion.Group, Kind: "BackupImport"}:              {rbac.ResourceBackupImports, ownObjectGrants},
	{Group: backupv1alpha1.GroupVersion.Group, Kind: "BackupStorage"}:             {rbac.ResourceBackupStorages, ownObjectGrants},
	{Group: monitoringv1alpha1.GroupVersion.Group, Kind: "MonitoringDestination"}: {rbac.ResourceMonitoringDestinations, ownObjectGrants},
	{Group: extensionsv1alpha1.GroupVersion.Group, Kind: "Plugin"}:                {rbac.ResourcePlugins, ownObjectGrants},
	{Group: extensionsv1alpha1.GroupVersion.Group, Kind: "InstalledExtension"}:    {rbac.ResourceInstalledExtensions, ownObjectGrants},
	{Group: corev1.GroupName, Kind: "Namespace"}:                                  {rbac.ResourceNamespaces, ownObjectGrants},
}

// eventResourceNames returns the RBAC resources lifecycle events are recorded
// for.
func eventResourceNames() []string {
	names := make([]string, 0, len(eventRules))
	for _, rule := range eventRules {
		if !slices.Contains(names, rule.resource) {
			names = append(names, rule.resource)
		}
	}
	return names
}

// eventRuleFor returns the rule for the kind of the object ref refers to.
func eventRuleFor(ref corev1.ObjectReference) (eventRule, bool) {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil {
		return eventRule{}, false
	}
	rule, ok := eventRules[gv.WithKind(ref.Kind).GroupKind()]
	return rule, ok
}

// ownObjectGrants requires read-events on the object the event is about.
func ownObjectGrants(cluster, resource string, ev *eventsv1.Event) []eventGrant {
	ref := ev.Regarding
	object := rbac.ClusterNamespacedObjectName(cluster, ref.Namespace, ref.Name)
	if ref.Namespace == "" {
		object = rbac.ClusterObjectName(cluster, ref.Name)
	}
	return []eventGrant{{resource, rbac.ActionReadEvents, object}}
}

// owningInstanceGrants requires read-events on the Instance the event's object
// belongs to, recorded in the event's instance annotation. An event that names
// no Instance needs the namespace-wide grant, never one on the object's own
// name, which may be any Instance's.
func owningInstanceGrants(cluster, resource string, ev *eventsv1.Event) []eventGrant {
	namespace := ev.Regarding.Namespace
	if namespace == "" {
		return nil
	}
	instance := ev.Annotations[events.AnnotationInstance]
	if instance == "" {
		instance = "*"
	}
	return []eventGrant{{resource, rbac.ActionReadEvents, rbac.ClusterNamespacedObjectName(cluster, namespace, instance)}}
}

// backupGrants authorizes Backup events as the getBackup gate authorizes the
// Backup: on its Instance, or, for an external backup, which has none,
// namespace-wide plus read on its BackupStorage. An external backup event that
// doesn't name its storage needs read on every storage of the namespace.
func backupGrants(cluster, resource string, ev *eventsv1.Event) []eventGrant {
	namespace := ev.Regarding.Namespace
	if namespace == "" || ev.Annotations[events.AnnotationInstance] != "" {
		return owningInstanceGrants(cluster, resource, ev)
	}
	storage := ev.Annotations[events.AnnotationBackupStorage]
	if storage == "" {
		storage = "*"
	}
	return []eventGrant{
		{rbac.ResourceBackupStorages, rbac.ActionRead, rbac.ClusterNamespacedObjectName(cluster, namespace, storage)},
		{resource, rbac.ActionReadEvents, rbac.ClusterNamespacedObjectName(cluster, namespace, "*")},
	}
}

// canReadEvent reports whether the caller can read ev: the grants its kind's
// rule requires, or read on platform-events for logins and logouts. Events
// about kinds without a rule are never shown.
func (h *rbacHandler) canReadEvent(ctx context.Context, cluster string, ev *eventsv1.Event) (bool, error) {
	grants := []eventGrant{{rbac.ResourcePlatformEvents, rbac.ActionRead, "*"}}
	if ev.Regarding.Kind != "User" {
		rule, ok := eventRuleFor(ev.Regarding)
		if !ok {
			return false, nil
		}
		grants = rule.grants(cluster, rule.resource, ev)
	}
	if len(grants) == 0 {
		return false, nil
	}
	for _, g := range grants {
		err := h.enforce(ctx, g.resource, g.action, g.object)
		if errors.Is(err, ErrInsufficientPermissions) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("enforce failed: %w", err)
		}
	}
	return true, nil
}
