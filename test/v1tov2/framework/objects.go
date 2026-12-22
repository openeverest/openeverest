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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
)

// ClusterSnapshot records every object of the cluster that a phase could
// change: its identity, and a hash of each part of it that is desired
// state.
type ClusterSnapshot struct {
	Taken   time.Time              `json:"taken"`
	Objects map[string]ObjectState `json:"objects"`
}

// ObjectState is what a ClusterSnapshot records of an object.
type ObjectState struct {
	UID types.UID `json:"uid"`
	// Parts holds a hash of each part: spec (or, for an object without
	// one, everything but metadata and status: a ConfigMap's data, a Role's
	// rules), labels, annotations, ownerReferences and finalizers.
	Parts map[string]string `json:"parts"`
}

// Object parts a ClusterSnapshot hashes.
const (
	PartSpec            = "spec"
	PartLabels          = "labels"
	PartAnnotations     = "annotations"
	PartOwnerReferences = "ownerReferences"
	PartFinalizers      = "finalizers"
)

// skippedResources are the resources a ClusterSnapshot leaves out: those
// that churn on their own, such as the CertificateSigningRequests the
// kubelets make and kube-controller-manager deletes once approved for an
// hour, those other checks cover (pods), and those served by aggregated
// APIs that compute them.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var skippedResources = map[schema.GroupResource]bool{
	{Resource: "events"}:                                                   true,
	{Group: "events.k8s.io", Resource: "events"}:                           true,
	{Group: "coordination.k8s.io", Resource: "leases"}:                     true,
	{Group: "certificates.k8s.io", Resource: "certificatesigningrequests"}: true,
	{Resource: "endpoints"}:                                                true,
	{Group: "discovery.k8s.io", Resource: "endpointslices"}:                true,
	{Resource: "pods"}:                                                     true,
	{Resource: "nodes"}:                                                    true,
	{Resource: "componentstatuses"}:                                        true,
	{Group: "storage.k8s.io", Resource: "csinodes"}:                        true,
	{Group: "packages.operators.coreos.com", Resource: "packagemanifests"}: true,
	{Group: "metrics.k8s.io", Resource: "pods"}:                            true,
	{Group: "metrics.k8s.io", Resource: "nodes"}:                           true,
}

// churningAnnotations are annotations controllers rewrite on their own.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a map.
var churningAnnotations = map[string]bool{
	"kubectl.kubernetes.io/last-applied-configuration": true,
	"control-plane.alpha.kubernetes.io/leader":         true,
}

// filterAnnotations returns annotations without those controllers rewrite
// on their own.
func filterAnnotations(a map[string]string) map[string]string {
	out := make(map[string]string, len(a))
	for k, v := range a {
		if !churningAnnotations[k] {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SnapshotCluster records every object of every listable resource, in every
// namespace, but skippedResources.
func SnapshotCluster(ctx context.Context, c *Cluster) (*ClusterSnapshot, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(c.Config)
	if err != nil {
		return nil, fmt.Errorf("create the discovery client: %w", err)
	}
	dyn, err := dynamic.NewForConfig(c.Config)
	if err != nil {
		return nil, fmt.Errorf("create the dynamic client: %w", err)
	}
	// A group whose aggregated API is down is left out, rather than failing
	// the snapshot: OLM's packageserver restarts on its own.
	lists, err := dc.ServerPreferredResources()
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return nil, fmt.Errorf("discover the resources: %w", err)
	}
	s := &ClusterSnapshot{Taken: time.Now().UTC(), Objects: make(map[string]ObjectState)}
	for _, l := range lists {
		gv, err := schema.ParseGroupVersion(l.GroupVersion)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", l.GroupVersion, err)
		}
		for _, r := range l.APIResources {
			if !snapshotted(gv, r) {
				continue
			}
			items, err := dyn.Resource(gv.WithResource(r.Name)).List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, fmt.Errorf("list %s: %w", gv.WithResource(r.Name), err)
			}
			for i := range items.Items {
				o := &items.Items[i]
				s.Objects[objectKey(gv.Group, r.Kind, o.GetNamespace(), o.GetName())] = objectState(o)
			}
		}
	}
	return s, nil
}

// snapshotted reports whether a ClusterSnapshot records the objects of
// the resource r of gv: a listable resource, not a subresource, but
// skippedResources.
func snapshotted(gv schema.GroupVersion, r metav1.APIResource) bool {
	return !strings.Contains(r.Name, "/") && slices.Contains(r.Verbs, "list") &&
		!skippedResources[schema.GroupResource{Group: gv.Group, Resource: r.Name}]
}

// objectKey names an object in a ClusterSnapshot: group/Kind
// namespace/name, the group empty for the core group.
func objectKey(group, kind, namespace, name string) string {
	return group + "/" + kind + " " + namespace + "/" + name
}

func objectState(o *unstructured.Unstructured) ObjectState {
	spec, ok := o.Object["spec"]
	if !ok {
		rest := maps.Clone(o.Object)
		for _, k := range []string{fieldMetadata, fieldStatus, fieldAPIVersion, fieldKind} {
			delete(rest, k)
		}
		// The controller manager rewrites the rules of an aggregated
		// ClusterRole from the ClusterRoles its aggregationRule selects:
		// the rules churn, the aggregationRule is the desired state.
		if o.GroupVersionKind().GroupKind() == aggregatedRole && rest["aggregationRule"] != nil {
			delete(rest, "rules")
		}
		if ownedByOperatorGroup(o) {
			rest = operatorGroupRole(rest)
		}
		spec = rest
	}
	return ObjectState{
		UID: o.GetUID(),
		Parts: map[string]string{
			PartSpec:            hash(spec),
			PartLabels:          hash(o.GetLabels()),
			PartAnnotations:     hash(filterAnnotations(o.GetAnnotations())),
			PartOwnerReferences: hash(o.GetOwnerReferences()),
			PartFinalizers:      hash(o.GetFinalizers()),
		},
	}
}

// ownedByOperatorGroup reports whether o is a ClusterRole that OLM made
// for an OperatorGroup (olm.og.<group>.<admin|edit|view>-<hash>): OLM
// marks it with the label olm.owner.kind=OperatorGroup.
func ownedByOperatorGroup(o *unstructured.Unstructured) bool {
	return o.GroupVersionKind().GroupKind() == aggregatedRole && o.GetLabels()[olmOwnerKindLabel] == "OperatorGroup"
}

// olmOwnerKindLabel is the label OLM marks the objects it makes for an
// owner with, with the owner's kind.
const olmOwnerKindLabel = "olm.owner.kind"

// operatorGroupRole returns the desired state of the ClusterRole of an
// OperatorGroup, rest: its aggregationRule, with the selectors in no
// particular order. OLM builds the selectors from a map of the group's
// APIs, so it writes them in a new order now and then (OLM v0.27
// getClusterRoleAggregationRule), and the rules they aggregate churn
// with them. A rule OLM wrote without an aggregationRule churns too.
func operatorGroupRole(rest map[string]any) map[string]any {
	out := maps.Clone(rest)
	delete(out, "rules")
	agg, ok := out["aggregationRule"].(map[string]any)
	if !ok {
		return out
	}
	selectors, ok := agg["clusterRoleSelectors"].([]any)
	if !ok {
		return out
	}
	sorted := slices.Clone(selectors)
	slices.SortFunc(sorted, func(a, b any) int { return strings.Compare(hash(a), hash(b)) })
	agg = maps.Clone(agg)
	agg["clusterRoleSelectors"] = sorted
	out["aggregationRule"] = agg
	return out
}

func hash(v any) string {
	raw, err := json.Marshal(v) // Sorts map keys.
	if err != nil {
		panic(fmt.Sprintf("hash %T: %v", v, err))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// aggregatedRole is the kind of the objects whose rules an aggregationRule
// makes.
//
//nolint:gochecknoglobals // a constant, which Go can't declare of a struct.
var aggregatedRole = schema.GroupKind{Group: "rbac.authorization.k8s.io", Kind: "ClusterRole"}

// Top-level fields of an object that aren't its desired state.
const (
	fieldMetadata   = "metadata"
	fieldStatus     = "status"
	fieldAPIVersion = "apiVersion"
	fieldKind       = "kind"
)

// Change is what happened to an object between two ClusterSnapshots.
type Change string

// Changes.
const (
	Created  Change = "created"
	Deleted  Change = "deleted"
	Replaced Change = "replaced"
	Changed  Change = "changed"
)

// Allow allows a phase a change to the objects it matches. Group, Kind,
// Namespace and Name are path.Match patterns; empty matches anything.
type Allow struct {
	Group, Kind, Namespace, Name string
	// Changes are the changes allowed; empty allows any, or only Changed
	// when Parts is set.
	Changes []Change
	// Parts are the parts a Changed object may change; empty allows any.
	Parts []string
	// Why says why the phase makes the change, for the reader.
	Why string
}

func (a Allow) matches(key string, ch Change, parts []string) bool {
	gk, nn, _ := strings.Cut(key, " ")
	group, kind, _ := strings.Cut(gk, "/")
	ns, name, _ := strings.Cut(nn, "/")
	for _, p := range [][2]string{{a.Group, group}, {a.Kind, kind}, {a.Namespace, ns}, {a.Name, name}} {
		if ok, _ := path.Match(p[0], p[1]); p[0] != "" && !ok {
			return false
		}
	}
	changes := a.Changes
	if len(changes) == 0 && len(a.Parts) > 0 {
		changes = []Change{Changed}
	}
	if len(changes) > 0 && !slices.Contains(changes, ch) {
		return false
	}
	if ch == Changed && len(a.Parts) > 0 {
		for _, p := range parts {
			if !slices.Contains(a.Parts, p) {
				return false
			}
		}
	}
	return true
}

// DiffCluster returns the changes between two ClusterSnapshots that no
// Allow allows, one line per object, sorted.
func DiffCluster(before, after *ClusterSnapshot, allow ...Allow) []string {
	var out []string
	report := func(key string, ch Change, parts []string) {
		for _, a := range allow {
			if a.matches(key, ch, parts) {
				return
			}
		}
		line := key + " " + string(ch)
		if len(parts) > 0 {
			line += ": " + strings.Join(parts, ", ")
		}
		out = append(out, line)
	}
	for key, b := range before.Objects {
		a, ok := after.Objects[key]
		switch {
		case !ok:
			report(key, Deleted, nil)
		case a.UID != b.UID:
			report(key, Replaced, nil)
		default:
			var parts []string
			keys := slices.Sorted(maps.Keys(b.Parts))
			for p := range a.Parts {
				if _, ok := b.Parts[p]; !ok {
					keys = append(keys, p)
				}
			}
			slices.Sort(keys)
			for _, p := range keys {
				if a.Parts[p] != b.Parts[p] {
					parts = append(parts, p)
				}
			}
			if len(parts) > 0 {
				report(key, Changed, parts)
			}
		}
	}
	for key := range after.Objects {
		if _, ok := before.Objects[key]; !ok {
			report(key, Created, nil)
		}
	}
	slices.Sort(out)
	return out
}

// Write writes the snapshot to path, as JSON, for the artifacts of a run.
func (s *ClusterSnapshot) Write(file string) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the cluster snapshot: %w", err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		return fmt.Errorf("write the cluster snapshot: %w", err)
	}
	return nil
}
