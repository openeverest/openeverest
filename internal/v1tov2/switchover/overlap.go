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
	"slices"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chartutil"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// overlapTimeout is how long remove-v1-release waits for the v1 objects
// that v2 renders to be gone.
const overlapTimeout = 3 * time.Minute

// renderedObject is an object a v2 chart renders: its kind, and where it
// goes once Helm puts a namespaced object without a namespace in the
// release namespace.
type renderedObject struct {
	gvk       schema.GroupVersionKind
	namespace string
	name      string
	// release is the release that renders it.
	release string
	// obj is the object as rendered.
	obj *unstructured.Unstructured
}

func (r renderedObject) String() string { return r.match().String() }

func (r renderedObject) match() helmx.Match {
	return helmx.Match{Kind: r.gvk.Kind, Namespace: r.namespace, Name: r.name}
}

// is reports whether r is the object ref names, by kind, namespace and
// name.
func (r renderedObject) is(ref kube.ObjRef) bool {
	gv, _ := schema.ParseGroupVersion(ref.APIVersion)
	return r.gvk.Group == gv.Group && r.gvk.Kind == ref.Kind && r.namespace == ref.Namespace && r.name == ref.Name
}

// renderedRelease is a release switch installs, and what it renders.
type renderedRelease struct {
	chart     planfile.ChartLock
	release   string
	namespace string
	core      bool
	objects   []renderedObject
}

// renderV2 renders the charts switch installs, core then providers, the
// way it installs them: the core chart with the v1 values it carries over.
// It renders client-side, with the API versions the cluster serves, so
// what a template looks up in the cluster renders as when it finds
// nothing: a superset of what the install renders.
func (s *switcher) renderV2(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]renderedRelease, error) {
	if sc.Lock == nil {
		return nil, nil
	}
	v1, err := v1Values(ctx, sc, l)
	if err != nil {
		return nil, err
	}
	values, _ := platform.CoreValues(v1)
	r, err := newRenderer(sc)
	if err != nil {
		return nil, err
	}
	out := []renderedRelease{{
		chart: sc.Lock.Core, release: s.coreRelease(sc.Lock), namespace: s.o.SystemNamespace, core: true,
	}}
	for _, c := range extensionsInOrder(sc.Lock) {
		out = append(out, renderedRelease{chart: c, release: c.Release, namespace: s.o.providersNamespace()})
	}
	for i := range out {
		rel := &out[i]
		vals := map[string]any(nil)
		if rel.core {
			vals = values
		}
		if rel.objects, err = r.render(ctx, sc, rel.chart, rel.release, rel.namespace, vals); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// renderer renders charts client-side, as the cluster would.
type renderer struct {
	kubeVersion *chartutil.KubeVersion
	apiVersions chartutil.VersionSet
	mapper      meta.RESTMapper
}

func newRenderer(sc *steps.Context) (*renderer, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(sc.REST)
	if err != nil {
		return nil, err
	}
	info, err := dc.ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("read the Kubernetes version: %w", err)
	}
	vs, err := action.GetVersionSet(dc)
	if err != nil {
		return nil, fmt.Errorf("read the API versions: %w", err)
	}
	return &renderer{
		kubeVersion: &chartutil.KubeVersion{Version: info.GitVersion, Major: info.Major, Minor: info.Minor},
		apiVersions: vs,
		mapper:      sc.Client.RESTMapper(),
	}, nil
}

// render renders chart c as release in namespace with values, and returns
// the objects of its manifest whose kind the cluster serves: an object of
// another kind can't exist yet.
func (r *renderer) render(ctx context.Context, sc *steps.Context, c planfile.ChartLock, release, namespace string,
	values map[string]any,
) ([]renderedObject, error) {
	ch, err := loadChart(sc, c)
	if err != nil {
		return nil, err
	}
	in := action.NewInstall(&action.Configuration{Log: sc.Out.Log().Printf})
	in.DryRun, in.ClientOnly, in.Replace = true, true, true
	in.ReleaseName, in.Namespace = release, namespace
	in.KubeVersion, in.APIVersions = r.kubeVersion, r.apiVersions
	rel, err := in.RunWithContext(ctx, ch, values)
	if err != nil {
		return nil, fmt.Errorf("render %s %s: %w", c.Chart, c.Version, err)
	}
	objs, err := helmx.DecodeManifest(rel.Manifest)
	if err != nil {
		return nil, fmt.Errorf("render %s %s: %w", c.Chart, c.Version, err)
	}
	out := make([]renderedObject, 0, len(objs))
	for _, u := range objs {
		gvk := u.GroupVersionKind()
		mapping, err := r.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if meta.IsNoMatchError(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("render %s %s: %s: %w", c.Chart, c.Version, gvk.Kind, err)
		}
		ns := ""
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
			ns = u.GetNamespace()
			if ns == "" {
				ns = namespace
			}
		}
		out = append(out, renderedObject{gvk: gvk, namespace: ns, name: u.GetName(), release: release, obj: u})
	}
	return out, nil
}

// exists returns the live object r names, nil when there is none.
func (r renderedObject) exists(ctx context.Context, c client.Reader) (*metav1.PartialObjectMetadata, error) {
	m := &metav1.PartialObjectMetadata{}
	m.SetGroupVersionKind(r.gvk)
	if err := c.Get(ctx, client.ObjectKey{Namespace: r.namespace, Name: r.name}, m); err != nil {
		if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
			return nil, nil //nolint:nilnil // none
		}
		return nil, fmt.Errorf("read %s: %w", r, err)
	}
	return m, nil
}

// keptV1Objects returns what switch keeps of the v1 releases' objects, the
// platform objects, and v2's platform objects create-platform created:
// the objects of the core chart's that are live and among them stay as
// they are, and the core release leaves them out.
func (s *switcher) keptV1Objects(ctx context.Context, sc *steps.Context, l *state.Ledger) ([]kube.ObjRef, error) {
	v1, err := v1Values(ctx, sc, l)
	if err != nil {
		return nil, err
	}
	_, tlsSecret := serverTLS(v1)
	platform := platformObjects(s.o.SystemNamespace, tlsSecret, serverServiceName(v1))
	kept := append(slices.Clone(platform), createdPlatform(s.o.SystemNamespace)...)
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			if releaseAction(r, platform) != actionDelete {
				kept = append(kept, r)
			}
		}
	}
	return kept, nil
}

// coreDrop returns what the core release leaves out: the objects it
// renders that are live and that switch keeps, the platform objects
// create-platform wrote or handed over above all.
func (s *switcher) coreDrop(ctx context.Context, sc *steps.Context, l *state.Ledger, releases []renderedRelease) ([]helmx.Match, error) {
	kept, err := s.keptV1Objects(ctx, sc, l)
	if err != nil {
		return nil, err
	}
	var drop []helmx.Match
	for _, rel := range releases {
		if !rel.core {
			continue
		}
		for _, o := range rel.objects {
			if !slices.ContainsFunc(kept, o.is) {
				continue
			}
			live, err := o.exists(ctx, sc.Client)
			if err != nil {
				return nil, err
			}
			if live != nil {
				drop = append(drop, o.match())
			}
		}
	}
	return drop, nil
}

// v1Overlap returns the v1 objects remove-v1-release deleted, the
// namespaces of deleted among them, that a v2 chart renders too: Helm
// refuses to install over them, so they must be gone first.
func v1Overlap(l *state.Ledger, releases []renderedRelease, platform []kube.ObjRef, deleted []string) []kube.ObjRef {
	var out []kube.ObjRef
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			switch releaseAction(r, platform) {
			case actionDelete:
			case actionNamespace:
				if !slices.Contains(deleted, r.Name) {
					continue
				}
			case actionKeepCRD, actionKeepV1Object, actionKeepPlatform:
				continue
			}
			for _, v2 := range releases {
				if slices.ContainsFunc(v2.objects, func(o renderedObject) bool { return o.is(r) }) {
					out = append(out, r)
					break
				}
			}
		}
	}
	return out
}

// waitOverlapGone waits until the v1 objects of overlap are gone.
func (s *switcher) waitOverlapGone(ctx context.Context, sc *steps.Context, overlap []kube.ObjRef) error {
	if len(overlap) == 0 {
		return nil
	}
	return s.wait(ctx, sc, "the v1 objects v2 installs anew to be gone", overlapTimeout, func(ctx context.Context) (bool, string, error) {
		var left []string
		for _, r := range overlap {
			live, err := getRecorded(ctx, sc.Client, r)
			if err != nil {
				return false, "", err
			}
			if live != nil {
				left = append(left, r.String())
			}
		}
		return len(left) == 0, "left: " + strings.Join(left, ", "), nil
	})
}

// checkOverlap checks that nothing switch installs exists already, but
// what the core release leaves out: Helm would refuse to install over
// it, or take it over.
func (s *switcher) checkOverlap(ctx context.Context, sc *steps.Context) error {
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	releases, err := s.renderV2(ctx, sc, l)
	if err != nil {
		return err
	}
	drop, err := s.coreDrop(ctx, sc, l, releases)
	if err != nil {
		return err
	}
	var found []string
	n := 0
	for _, rel := range releases {
		for _, o := range rel.objects {
			if rel.core && slices.Contains(drop, o.match()) {
				continue
			}
			n++
			live, err := o.exists(ctx, sc.Client)
			if err != nil {
				return err
			}
			if live != nil {
				found = append(found, fmt.Sprintf("%s (release %s)%s", o, rel.release, v1Origin(l, live)))
			}
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("%d objects that v2 installs exist already, and Helm would refuse to install over them: %s;"+
			" delete them, or move them away, then run switch again",
			len(found), strings.Join(found, "; "),
		)
	}
	sc.Out.Actionf("none of the %d objects v2 installs exists; the core release leaves out %d kept from v1", n, len(drop))
	return nil
}

// v1Origin says which v1 release rendered live, if one did.
func v1Origin(l *state.Ledger, live *metav1.PartialObjectMetadata) string {
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			if r.UID == live.UID {
				return ", rendered by the v1 release " + rel.Namespace + "/" + rel.Name
			}
		}
	}
	return ""
}
