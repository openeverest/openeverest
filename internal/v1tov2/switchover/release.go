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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Helm's ownership metadata, which switch removes from the namespaces it
// keeps.
const (
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
	managedByLabel                 = "app.kubernetes.io/managed-by"
	helmManagedBy                  = "Helm"
)

// discoveryTimeout bounds the wait for v1's APIServices to be gone, and
// the groups they served to be discovered again.
const discoveryTimeout = 2 * time.Minute

// platformObjects returns the objects of the system namespace that
// remove-v1-release keeps: v1's accounts, JWT key, revoked sessions,
// settings and RBAC policy, which rollback gives back to v1 as they are
// and finalize deletes, and the server's certificate and Service, whose
// address must stay, which create-platform hands over to v2.
func platformObjects(systemNamespace, tlsSecret, serverService string) []kube.ObjRef {
	ref := func(kind, name string) kube.ObjRef {
		return kube.ObjRef{APIVersion: "v1", Kind: kind, Namespace: systemNamespace, Name: name}
	}
	var out []kube.ObjRef
	for _, kind := range []string{kindSecret, kindConfigMap} {
		for _, name := range names.V1Platform(kind) {
			out = append(out, ref(kind, name))
		}
	}
	return append(out, ref(kindSecret, tlsSecret), ref(kindService, serverService))
}

// deleteReason says why remove-v1-release deletes r, where the user must
// know: v2 creates the server's Ingress anew.
func deleteReason(r kube.ObjRef) string {
	if r.Kind == "Ingress" {
		return "v2 creates it again; the ingress controller usually gives it the same address"
	}
	return ""
}

// createdPlatform returns v2's platform objects that create-platform
// creates from v1's, under their v2 names: the accounts, the initial
// admin password, the settings and the RBAC policy.
func createdPlatform(systemNamespace string) []kube.ObjRef {
	var out []kube.ObjRef
	for _, r := range names.Platform() {
		if r.Fate == names.Copied {
			out = append(out, kube.ObjRef{APIVersion: "v1", Kind: r.Kind, Namespace: systemNamespace, Name: r.V2})
		}
	}
	return out
}

func isPlatformObject(r kube.ObjRef, platform []kube.ObjRef) bool {
	return slices.ContainsFunc(platform, func(p kube.ObjRef) bool {
		return p.Kind == r.Kind && p.Namespace == r.Namespace && p.Name == r.Name
	})
}

// releaseObjectAction is what remove-v1-release does with an object of a
// v1 release's manifest.
type releaseObjectAction int

const (
	actionDelete releaseObjectAction = iota
	// actionKeepCRD: deleting a CRD deletes every object of its kind, and
	// v1's CRDs are release templates when installed with
	// everest-crds.enabled=true.
	actionKeepCRD
	// actionKeepV1Object: finalize deletes v1's objects, orphaning what
	// they own.
	actionKeepV1Object
	// actionKeepPlatform: create-platform hands them over to v2, or
	// leaves them to rollback and finalize.
	actionKeepPlatform
	// actionNamespace: decided once every other object is gone.
	actionNamespace
)

func releaseAction(r kube.ObjRef, platform []kube.ObjRef) releaseObjectAction {
	gv, _ := schema.ParseGroupVersion(r.APIVersion)
	switch {
	case r.Kind == kindCRD && gv.Group == crdGVK().Group:
		return actionKeepCRD
	case ledger.IsV1Group(gv.Group):
		return actionKeepV1Object
	case gv.Group == "" && r.Kind == kindNamespace:
		return actionNamespace
	case isPlatformObject(r, platform):
		return actionKeepPlatform
	default:
		return actionDelete
	}
}

// removeV1Releases removes the v1 Helm releases, the main one and one per
// DB namespace, object by object, then their records. helm uninstall
// would run the main release's pre-delete hook, which deletes every
// DatabaseCluster, and delete the DB namespaces the releases render. So:
// CRDs, v1 objects and the platform objects stay, the system and DB
// namespaces stay without Helm's ownership metadata, and another namespace
// a release rendered is deleted only when it holds nothing but what the
// release put in it.
func (s *switcher) removeV1Releases(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	values, err := v1Values(ctx, sc, l)
	if err != nil {
		return err
	}
	_, tlsSecret := serverTLS(values)
	platform := platformObjects(s.o.SystemNamespace, tlsSecret, serverServiceName(values))
	manifest := make(map[types.UID]bool)
	var namespaces []kube.ObjRef
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			manifest[r.UID] = true
			switch releaseAction(r, platform) {
			case actionDelete:
				if err := deleteRecorded(ctx, sc, r, deleteReason(r)); err != nil {
					return err
				}
			case actionNamespace:
				namespaces = append(namespaces, r)
			case actionKeepCRD, actionKeepV1Object, actionKeepPlatform:
				sc.Out.Log().Printf("keep %s", r)
			}
		}
	}
	deleted, err := s.removeNamespaces(ctx, sc, namespaces, manifest)
	if err != nil {
		return err
	}
	if err := deleteAPIServices(ctx, sc, l, deleted); err != nil {
		return err
	}
	if err := s.waitRemoved(ctx, sc, l, platform, deleted); err != nil {
		return err
	}
	for _, rel := range l.V1Releases {
		for _, r := range rel.Records {
			if err := deleteRecorded(ctx, sc, r, "record of the v1 release "+rel.Namespace+"/"+rel.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// waitRemoved waits until the v1 objects v2 renders too are gone, the
// namespaces of deleted among them, since Helm refuses to install over
// them, and v1's APIServices are gone with the groups they served
// discovered again. Other breakage, in the window without an operator,
// doesn't stop it: Helm tolerates it, and verify compares the API with
// what was broken before switch.
func (s *switcher) waitRemoved(ctx context.Context, sc *steps.Context, l *state.Ledger, platform []kube.ObjRef, deleted []string) error {
	v2, err := s.renderV2(ctx, sc, l)
	if err != nil {
		return err
	}
	if err := s.waitOverlapGone(ctx, sc, v1Overlap(l, v2, platform, deleted)); err != nil {
		return err
	}
	return s.wait(ctx, sc, "v1's APIServices to be gone", discoveryTimeout, func(ctx context.Context) (bool, string, error) {
		return v1APIServicesGone(ctx, sc, l, deleted)
	})
}

// removeNamespaces removes the namespaces the releases render, but the
// system and DB ones and those that hold what the releases didn't put
// there, and returns those it removed.
func (s *switcher) removeNamespaces(ctx context.Context, sc *steps.Context, namespaces []kube.ObjRef, manifest map[types.UID]bool) ([]string, error) {
	keep := append(slices.Clone(dbNamespaces(sc)), s.o.SystemNamespace)
	var deleted []string
	for _, ns := range namespaces {
		if err := checkExported(sc, ns.Name); err != nil {
			return nil, err
		}
		if slices.Contains(keep, ns.Name) {
			if err := disownNamespace(ctx, sc, ns); err != nil {
				return nil, err
			}
			continue
		}
		live, err := getRecorded(ctx, sc.Client, ns)
		if err != nil {
			return nil, err
		}
		if live == nil || live.GetDeletionTimestamp() != nil {
			deleted = append(deleted, ns.Name)
			continue
		}
		foreign, err := s.foreignContent(ctx, sc, ns.Name, manifest)
		if err != nil {
			return nil, err
		}
		if len(foreign) > 0 {
			sc.Out.Actionf("keep the namespace %s, which holds what v1's release didn't put there: %s", ns.Name, strings.Join(foreign, ", "))
			if err := disownNamespace(ctx, sc, ns); err != nil {
				return nil, err
			}
			continue
		}
		if err := deleteRecorded(ctx, sc, ns, "rendered by v1's release, and holds nothing else"); err != nil {
			return nil, err
		}
		deleted = append(deleted, ns.Name)
	}
	return deleted, nil
}

// exportNamespacesDir is where prepare exports the namespaces, with the
// Helm ownership metadata and managed-by label rollback puts back:
// export/namespaces/<name>.yaml.
const exportNamespacesDir = "export/namespaces"

// checkExported refuses to change the namespace name unless prepare's
// export holds it, as it was.
func checkExported(sc *steps.Context, name string) error {
	path := filepath.Join(sc.Workdir, filepath.FromSlash(exportNamespacesDir), name+".yaml")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("the export has no copy of the namespace %s (%s), which rollback restores: run switch with prepare's work directory: %w",
			name, path, err,
		)
	}
	return nil
}

// disownNamespace removes Helm's ownership metadata from the namespace ns,
// so that no Helm action ties it to the v1 release again.
func disownNamespace(ctx context.Context, sc *steps.Context, ns kube.ObjRef) error {
	u, err := getRecorded(ctx, sc.Client, ns)
	if err != nil || u == nil {
		return err
	}
	var ops []op
	for _, a := range []string{helmReleaseNameAnnotation, helmReleaseNamespaceAnnotation} {
		if _, ok := u.GetAnnotations()[a]; ok {
			ops = append(ops, op{Op: opRemove, Path: "/metadata/annotations/" + pointerEscape(a)})
		}
	}
	if u.GetLabels()[managedByLabel] == helmManagedBy {
		ops = append(ops, op{Op: opRemove, Path: "/metadata/labels/" + pointerEscape(managedByLabel)})
	}
	if len(ops) == 0 {
		return nil
	}
	if _, err := patchRecorded(ctx, sc.Client, ns, nil, ops); err != nil {
		return err
	}
	sc.Out.Actionf("keep the namespace %s, without Helm's ownership", ns.Name)
	return nil
}

// isForeign reports whether an object of gvk that a release didn't
// render, and that nothing owns, is worth keeping its namespace for: data,
// workloads, and custom resources other than OLM's.
func isForeign(gvk schema.GroupVersionKind) bool {
	switch gvk.Group {
	case "":
		return gvk.Kind == "Pod" || gvk.Kind == "PersistentVolumeClaim"
	case "apps":
		return gvk.Kind == "Deployment" || gvk.Kind == "StatefulSet" || gvk.Kind == "DaemonSet"
	case "batch":
		return true
	case "snapshot.storage.k8s.io":
		return true
	case "operators.coreos.com", "packages.operators.coreos.com":
		return false
	}
	return strings.Contains(gvk.Group, ".") && !strings.HasSuffix(gvk.Group, ".k8s.io")
}

// foreignContent returns what namespace ns holds that the v1 releases
// didn't put there, and that is worth keeping it for.
func (s *switcher) foreignContent(ctx context.Context, sc *steps.Context, ns string, manifest map[types.UID]bool) ([]string, error) {
	kinds, err := s.kinds(sc)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, gvk := range kinds {
		if !isForeign(gvk) {
			continue
		}
		l := &metav1.PartialObjectMetadataList{}
		l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := sc.Client.List(ctx, l, client.InNamespace(ns)); err != nil {
			if kube.IsNoKind(err) || client.IgnoreNotFound(err) == nil {
				continue
			}
			return nil, fmt.Errorf("list %s in %s: %w", gvk.Kind, ns, err)
		}
		for _, m := range l.Items {
			if manifest[m.UID] || len(m.OwnerReferences) > 0 || m.DeletionTimestamp != nil {
				continue
			}
			out = append(out, gvk.Kind+" "+m.Name)
		}
	}
	return out, nil
}

// deleteAPIServices deletes the APIServices the ledger records that are
// v1's (v1APIService): their workloads went with the release, and an
// APIService whose Service is gone breaks the API discovery of every
// client. Others, served from the system or a DB namespace by what the
// user put there, stay.
func deleteAPIServices(ctx context.Context, sc *steps.Context, l *state.Ledger, deleted []string) error {
	for _, a := range l.APIServices {
		live, err := getRecorded(ctx, sc.Client, a)
		if err != nil {
			return err
		}
		if live == nil {
			continue
		}
		if !v1APIService(l, live, deleted) {
			sc.Out.Log().Printf("keep %s: its Service isn't v1's", a)
			continue
		}
		if err := deleteRecorded(ctx, sc, a, "an APIService of v1's release"); err != nil {
			return err
		}
	}
	return nil
}

// v1APIService reports whether the APIService a is v1's: its Service is
// one of the v1 releases' manifests, or runs in a namespace switch
// deleted, as OLM's packageserver does in everest-olm.
func v1APIService(l *state.Ledger, a *unstructured.Unstructured, deleted []string) bool {
	ns, _, _ := unstructured.NestedString(a.Object, "spec", "service", "namespace")
	name, _, _ := unstructured.NestedString(a.Object, "spec", "service", "name")
	if ns == "" {
		return false // served by kube-apiserver itself
	}
	if slices.Contains(deleted, ns) {
		return true
	}
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			if r.Kind == kindService && r.Namespace == ns && r.Name == name {
				return true
			}
		}
	}
	return false
}

// v1APIServicesGone reports whether the APIServices of v1 switch deleted
// are gone, and the API groups they served are discovered again: Helm
// tolerates other failed groups, which verify compares with what was
// broken before switch.
func v1APIServicesGone(ctx context.Context, sc *steps.Context, l *state.Ledger, deleted []string) (bool, string, error) {
	var gone []string
	for _, a := range l.APIServices {
		live, err := getRecorded(ctx, sc.Client, a)
		if err != nil {
			return false, "", err
		}
		if live == nil {
			gone = append(gone, apiServiceGroupVersion(a.Name))
			continue
		}
		if v1APIService(l, live, deleted) {
			return false, "the APIService " + a.Name + " isn't gone", nil
		}
	}
	if len(gone) == 0 {
		return true, "", nil
	}
	failed, err := failedGroups(sc.REST)
	if err != nil {
		return false, "", err
	}
	if still := slices.DeleteFunc(failed, func(g string) bool { return !slices.Contains(gone, g) }); len(still) > 0 {
		return false, "discovery fails for " + strings.Join(still, ", "), nil
	}
	return true, "", nil
}

// verifyV1ReleasesGone checks that no record of a v1 release is left.
func (s *switcher) verifyV1ReleasesGone(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	var left []string
	for _, rel := range l.V1Releases {
		for _, r := range rel.Records {
			u, err := getRecorded(ctx, sc.Client, r)
			if err != nil {
				return err
			}
			if u != nil {
				left = append(left, r.Key())
			}
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("records of v1 releases are left: %s", strings.Join(left, ", "))
	}
	return nil
}
