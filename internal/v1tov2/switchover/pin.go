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

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// initContainer is where an operator's pods run the init image the
// operator injects: the init container of a StatefulSet of the cluster.
type initContainer struct {
	stsSuffix, container string
}

// initContainers are those of the engines whose operators inject their own
// image as an init container: PXC and PSMDB.
func initContainers() map[inventory.Engine]initContainer {
	return map[inventory.Engine]initContainer{
		inventory.EnginePXC:   {stsSuffix: "-pxc", container: "pxc-init"},
		inventory.EnginePSMDB: {stsSuffix: "-rs0", container: "mongo-init"},
	}
}

// providerFieldManager returns the field manager the provider of engine
// applies its resources with: provider-<Provider name>, as the provider
// runtime names it (provider-runtime/controller Context.Apply). The
// provider's first apply then takes the pin away, as adopt expects.
func providerFieldManager(lock *planfile.Lock, engine string) (string, error) {
	if lock != nil {
		for _, c := range lock.Extensions {
			if c.Extension == engine && c.ProviderName != "" {
				return "provider-" + c.ProviderName, nil
			}
		}
	}
	return "", fmt.Errorf("the lockfile names no provider for %s", engine)
}

// pinInitImages sets, on each PXC and PSMDB cluster, the init image to the
// one its pods run. These operators inject their own image as an init
// container, referenced as docker.io/percona/... by v1's OLM catalog and
// percona/... by the v2 charts: that difference alone would roll every
// StatefulSet once the v2 operator takes over.
//
// The pin is applied with server-side apply as the provider's field
// manager: the provider's first apply, at adoption, leaves the field out
// and so removes it, within the roll adoption causes anyway, and later
// crVersion upgrades run the new operator's init image. A pin owned by any
// other manager would outlive adoption and break the first crVersion
// upgrade. The v1 Percona operators still run at this point and render the
// same image, so nothing rolls.
func (s *switcher) pinInitImages(ctx context.Context, sc *steps.Context) error {
	if sc.Plan == nil {
		return nil
	}
	l, err := sc.Ledger.Load(ctx)
	if err != nil {
		return err
	}
	var watch []pinned
	for _, db := range sc.Plan.Databases {
		if db.InitImagePin == nil {
			continue
		}
		p, err := pinOne(ctx, sc, l, db)
		if err != nil {
			return err
		}
		watch = append(watch, p...)
	}
	return s.settle(ctx, sc, watch)
}

// pinned is a StatefulSet whose cluster's init image switch pinned, and
// its generation then.
type pinned struct {
	sts        kube.ObjRef
	generation int64
}

// pinOne pins the init image of db, and returns its StatefulSet to watch,
// none when it pinned nothing now.
func pinOne(ctx context.Context, sc *steps.Context, l *state.Ledger, db planfile.DatabasePlan) ([]pinned, error) {
	ic, ok := initContainers()[inventory.Engine(db.Engine)]
	if !ok {
		return nil, nil
	}
	ref, cr, err := liveCR(ctx, sc, l, db)
	if err != nil {
		return nil, err
	}
	field := pointerFields(db.InitImagePin.Field)
	current, _, _ := unstructured.NestedString(cr.Object, field...)
	recorded := recordedPin(l, ref.UID, db.InitImagePin.Field)
	switch {
	case recorded != nil && current == recorded.Image:
		sc.Out.Actionf("%s: pinned earlier to %s", db.Key(), current)
		return nil, nil
	case recorded == nil && current != "":
		// Set before switch: keep it, and record it, so that rollback
		// leaves it.
		return nil, keepPin(ctx, sc, db, ref, cr, current)
	}
	sts, image, err := runningInitImage(ctx, sc, ref, ic)
	if err != nil {
		return nil, err
	}
	if recorded != nil && recorded.Image != image {
		return nil, fmt.Errorf("%s: the pin recorded is %s, but the pods run %s", db.Key(), recorded.Image, image)
	}
	if image != db.InitImagePin.Image {
		sc.Out.Actionf("%s: the pods run the init image %s, not %s as planned; pinning what runs", db.Key(), image, db.InitImagePin.Image)
	}
	manager, err := providerFieldManager(sc.Lock, db.Engine)
	if err != nil {
		return nil, err
	}
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		l.AddPin(state.PinRecord{Object: ref, Field: db.InitImagePin.Field, Image: image, CRVersion: crVersion(cr)})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("record the pin of %s: %w", db.Key(), err)
	}
	if err := applyPin(ctx, sc.Client, ref, field, image, manager); err != nil {
		return nil, fmt.Errorf("pin the init image of %s: %w", db.Key(), err)
	}
	sc.Out.Actionf("%s: pin %s to %s, as %s", db.Key(), db.InitImagePin.Field, image, manager)
	return pinnedSets(ctx, sc.Client, ref, sts)
}

// pinnedSets returns the StatefulSets of the cluster ref to watch once its
// init image is pinned, sts among them: the operators inject the init
// image into every StatefulSet of the cluster, PSMDB's config servers,
// mongos and every replica set, PXC's proxies.
func pinnedSets(ctx context.Context, c client.Reader, ref kube.ObjRef, sts *appsv1.StatefulSet) ([]pinned, error) {
	sets, err := clusterStatefulSets(ctx, c, ref)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(sets, func(s appsv1.StatefulSet) bool { return s.UID == sts.UID }) {
		sets = append(sets, *sts)
	}
	out := make([]pinned, 0, len(sets))
	for i := range sets {
		out = append(out, pinned{sts: statefulSetRecord(&sets[i]).ObjRef, generation: sets[i].Generation})
	}
	return out, nil
}

// liveCR returns the Percona resource of db the ledger records, and the
// live one.
func liveCR(ctx context.Context, sc *steps.Context, l *state.Ledger, db planfile.DatabasePlan) (kube.ObjRef, *unstructured.Unstructured, error) {
	ref, ok := perconaCR(l, db)
	if !ok {
		return ref, nil, fmt.Errorf("the ledger has no Percona resource of %s", db.Key())
	}
	cr, err := getRecorded(ctx, sc.Client, ref)
	if err != nil {
		return ref, nil, err
	}
	if cr == nil {
		return ref, nil, fmt.Errorf("%s is gone", ref)
	}
	return ref, cr, nil
}

// keepPin records the init image db's cluster ref, cr, sets already,
// image, as set before switch: Previous is Image. Switch leaves the field
// under the manager that set it, so the provider's first apply at
// adoption doesn't remove it, unlike a pin of switch's: adopt must not take
// it for a pin left behind, and the user's first crVersion upgrade must
// change it with the crVersion, as it had to under v1.
func keepPin(ctx context.Context, sc *steps.Context, db planfile.DatabasePlan, ref kube.ObjRef, cr *unstructured.Unstructured, image string) error {
	if err := sc.Ledger.Update(ctx, func(l *state.Ledger) error {
		l.AddPin(state.PinRecord{Object: ref, Field: db.InitImagePin.Field, Image: image, Previous: image, CRVersion: crVersion(cr)})
		return nil
	}); err != nil {
		return err
	}
	sc.Out.Actionf("%s: %s is set already, to %s; left as it is", db.Key(), db.InitImagePin.Field, image)
	return nil
}

// runningInitImage returns the StatefulSet of the Percona cluster ref, and
// the image of its init container ic.
func runningInitImage(ctx context.Context, sc *steps.Context, ref kube.ObjRef, ic initContainer) (*appsv1.StatefulSet, string, error) {
	sts := &appsv1.StatefulSet{}
	name := ref.Name + ic.stsSuffix
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: name}, sts); err != nil {
		return nil, "", fmt.Errorf("read the StatefulSet %s/%s of %s: %w", ref.Namespace, name, ref, err)
	}
	for _, c := range sts.Spec.Template.Spec.InitContainers {
		if c.Name == ic.container {
			return sts, c.Image, nil
		}
	}
	return nil, "", fmt.Errorf("the StatefulSet %s/%s has no init container %s to pin the image of", ref.Namespace, name, ic.container)
}

// settle checks, for a while, that the StatefulSets watch don't change:
// the operators render the pinned image as they did the default one, so a
// StatefulSet whose spec changes now would roll its pods.
func (s *switcher) settle(ctx context.Context, sc *steps.Context, watch []pinned) error {
	if len(watch) == 0 {
		return nil
	}
	deadline := time.Now().Add(s.o.pinSettle())
	for {
		for _, w := range watch {
			sts := &appsv1.StatefulSet{}
			if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: w.sts.Namespace, Name: w.sts.Name}, sts); err != nil {
				return fmt.Errorf("read %s: %w", w.sts, err)
			}
			if sts.Generation != w.generation {
				return fmt.Errorf("%w: %s changed after its cluster's init image was pinned (generation %d, was %d): its pods roll",
					report.ErrVerification, w.sts, sts.Generation, w.generation,
				)
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.o.poll()):
		}
	}
}

// applyPin applies image at field of ref's object, as manager. The apply
// carries the object's UID, a precondition: it fails, rather than creates
// the object, if it was deleted, or replaced, since the caller read it.
func applyPin(ctx context.Context, c client.Client, ref kube.ObjRef, field []string, image, manager string) error {
	u := objectOf(ref)
	u.SetUID(ref.UID)
	if err := unstructured.SetNestedField(u.Object, image, field...); err != nil {
		return err
	}
	return c.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(manager), client.ForceOwnership)
}

// perconaCR returns the ledger's record of db's Percona resource.
func perconaCR(l *state.Ledger, db planfile.DatabasePlan) (kube.ObjRef, bool) {
	gvk, _ := inventory.Engine(db.Engine).PerconaGVK()
	for _, r := range l.PerconaCRs {
		if r.Namespace == db.Namespace && r.Name == db.Name && (r.Kind == gvk.Kind || r.Engine == db.Engine) {
			return r.ObjRef, true
		}
	}
	return kube.ObjRef{}, false
}

// recordedPin returns the pin recorded for the object uid's field, nil if
// none.
func recordedPin(l *state.Ledger, uid types.UID, field string) *state.PinRecord {
	i := slices.IndexFunc(l.Pins, func(p state.PinRecord) bool { return p.Object.UID == uid && p.Field == field })
	if i < 0 {
		return nil
	}
	return &l.Pins[i]
}

// pointerFields returns the fields of a JSON pointer: /spec/initImage is
// spec, initImage.
func pointerFields(pointer string) []string {
	parts := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	r := strings.NewReplacer("~1", "/", "~0", "~")
	for i, p := range parts {
		parts[i] = r.Replace(p)
	}
	return parts
}

func crVersion(cr *unstructured.Unstructured) string {
	v, _, _ := unstructured.NestedString(cr.Object, "spec", "crVersion")
	return v
}
