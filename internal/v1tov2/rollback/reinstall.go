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

package rollback

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/postrender"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Files of the chart replayChart builds.
const (
	replayDir      = "openeverest-v1-to-v2"
	replayManifest = replayDir + "/manifest.yaml"
)

// replayChart returns the chart to reinstall the release rel from its
// record: its chart's metadata, values, schema and files, with templates
// that render exactly the manifest and hooks the record holds.
//
// A release record doesn't hold the chart's subcharts, so its templates
// alone don't render: v1's include OLM, kube-state-metrics and the
// monitoring operator, and helpers from the library chart common. The
// manifest the record holds is what v1 had deployed, subcharts included,
// so the release replays it instead of rendering the chart again.
func replayChart(rel *release.Release) (*chart.Chart, error) {
	if rel.Chart == nil || rel.Chart.Metadata == nil {
		return nil, fmt.Errorf("the record of %s/%s, revision %d, has no chart", rel.Namespace, rel.Name, rel.Version)
	}
	orig := rel.Chart
	md := *orig.Metadata
	ch := &chart.Chart{
		Metadata: &md,
		Lock:     orig.Lock,
		Values:   orig.Values,
		Schema:   orig.Schema,
	}
	// A release an earlier rollback reinstalled holds the files of its
	// replay: leave them out, or every rollback would add a copy of the
	// manifest until the record outgrows its Secret.
	for _, f := range orig.Files {
		if !strings.HasPrefix(f.Name, replayDir+"/") {
			ch.Files = append(ch.Files, f)
		}
	}
	add := func(file, data string) {
		ch.Files = append(ch.Files, &chart.File{Name: file, Data: []byte(data)})
		ch.Templates = append(ch.Templates, &chart.File{
			Name: "templates/" + strings.ReplaceAll(file, "/", "-"),
			Data: []byte(`{{ .Files.Get "` + file + `" }}`),
		})
	}
	add(replayManifest, rel.Manifest)
	for i, h := range rel.Hooks {
		add(replayDir+"/hooks/"+strconv.Itoa(i)+".yaml", h.Manifest)
	}
	return ch, nil
}

// maxRecordSize is the most a Helm record Secret holds, less a margin for
// what the reinstall changes in it: its status, times and post-rendered
// manifest.
const maxRecordSize = 1<<20 - 64<<10

// checkRecordSize returns an error when the record of the reinstall of rel
// with ch would not fit in its Secret, rather than Helm failing after
// it took the release's objects over.
func checkRecordSize(rel *release.Release, ch *chart.Chart) error {
	replayed := *rel
	replayed.Chart = ch
	b, err := helmx.EncodeRecord(&replayed)
	if err != nil {
		return err
	}
	if len(b) > maxRecordSize {
		return fmt.Errorf("the record of the reinstall of the v1 release %s/%s would be %d KiB, more than the %d KiB a Secret holds: "+
			"its chart's files are too large to replay; reinstall the release with helm, then run rollback again",
			rel.Namespace, rel.Name, len(b)>>10, maxRecordSize>>10,
		)
	}
	return nil
}

// postRenderer returns the post-renderer of the reinstall of rel: it sets
// each Subscription's startingCSV to the CSV v1 ran, on manual approval,
// and replaces the platform objects rel renders with what restore-platform
// made of them, so that Helm writes v1's metadata back without reverting
// what changed under v2 in the Secrets switch kept, e.g. a password.
func (r *rollback) postRenderer(ctx context.Context, sc *steps.Context, rel *release.Release, csvs map[string]string) (postrender.PostRenderer, error) { //nolint:ireturn // Helm's interface.
	rendered, err := helmx.DecodeManifest(rel.Manifest)
	if err != nil {
		return nil, fmt.Errorf("decode the manifest of %s/%s: %w", rel.Namespace, rel.Name, err)
	}
	var platform []*unstructured.Unstructured
	for _, exp := range r.o.Export.Platform {
		m := helmx.MatchOf(exp)
		if !slices.ContainsFunc(rendered, func(u *unstructured.Unstructured) bool {
			return u.GetKind() == m.Kind && u.GetName() == m.Name && (u.GetNamespace() == "" || u.GetNamespace() == m.Namespace || m.Namespace == "")
		}) {
			continue
		}
		want := r.exportedPlatform(exp)
		live, err := kube.Get(ctx, sc.Client, want.GroupVersionKind(), want.GetNamespace(), want.GetName())
		switch {
		case err == nil:
			want = cleanObject(platformRestored(live, want))
		case ignoreGone(err) != nil:
			return nil, fmt.Errorf("read %s %s/%s: %w", want.GetKind(), want.GetNamespace(), want.GetName(), err)
		}
		platform = append(platform, want)
	}
	prs := []postrender.PostRenderer{helmx.SetSubscriptionStartingCSV(rel.Namespace, csvs)}
	if len(platform) > 0 {
		prs = append(prs, helmx.Replace(platform...))
	}
	return helmx.Chain(prs...), nil
}

// startingCSVs returns the CSV each recorded Subscription ran, by
// namespace/name.
func startingCSVs(l *state.Ledger) map[string]string {
	csvs := make(map[string]string)
	for _, o := range l.OLM {
		for _, s := range o.Subscriptions {
			if csv := ranCSV(o, s); csv != "" {
				csvs[s.Namespace+"/"+s.Name] = csv
			}
		}
	}
	return csvs
}

// reinstallV1 reinstalls the v1 releases, the main one first, from the
// export:
//
//   - A release whose record switch left in place, because it stopped
//     before taking the release apart, is upgraded to itself, if any
//     object of its manifest is missing: that undoes freeze-v1 and
//     remove-olm.
//   - A release whose record is gone is installed again, taking over the
//     objects that are left: the namespaces and platform objects.
//
// Both replay the recorded manifest and hooks, without running the hooks:
// approve-installplans does what the DB namespaces' post-install hook does.
// It then scales the v1 Deployments that freeze-v1 scaled down back up,
// and labels the namespaces as the hooks do.
func (r *rollback) reinstallV1(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	h, err := r.o.helm(sc)
	if err != nil {
		return err
	}
	csvs := startingCSVs(l)
	for _, rr := range l.V1Releases {
		if err := r.reinstallRelease(ctx, sc, h, rr, csvs); err != nil {
			return err
		}
	}
	for _, w := range l.Workloads {
		u, ok, err := r.getWorkload(ctx, sc, l, w.ObjRef)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		replicas, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
		if found && replicas == int64(w.Replicas) {
			continue
		}
		ops := []map[string]any{testUID(u.GetUID()), addOp("/spec/replicas", w.Replicas)}
		if err := jsonPatch(ctx, sc, u, ops); err != nil {
			return err
		}
		sc.Out.Actionf("scale %s back to %d", w.ObjRef, w.Replicas)
	}
	// What the DB namespaces' post-install and post-upgrade hooks do
	// besides approving InstallPlans: label the namespace
	// app.kubernetes.io/managed-by=everest. Upgrading the main release to
	// itself sets it back to what the release renders, Helm.
	return r.restoreHelmOwnership(ctx, sc)
}

// getWorkload returns the Deployment ref names that freeze-v1 scaled
// down: the same object, or, when the reinstall created it again, the one
// a v1 release of the ledger owns now.
func (r *rollback) getWorkload(ctx context.Context, sc *steps.Context, l *state.Ledger, ref kube.ObjRef) (*unstructured.Unstructured, bool, error) {
	u, why, err := lookupRecorded(ctx, sc, kube.ObjRef{APIVersion: ref.APIVersion, Kind: ref.Kind, Namespace: ref.Namespace, Name: ref.Name})
	if err != nil || u == nil {
		if why != "" {
			sc.Out.Actionf("skip %s: %s", ref, why)
		}
		return nil, false, err
	}
	if ref.UID == "" || u.GetUID() == ref.UID {
		return u, true, nil
	}
	a := u.GetAnnotations()
	if slices.ContainsFunc(l.V1Releases, func(rr state.ReleaseRecord) bool {
		return a[helmReleaseNameAnnotation] == rr.Name && a[helmReleaseNamespaceAnnotation] == rr.Namespace
	}) {
		return u, true, nil
	}
	sc.Out.Actionf("skip %s: another object has its name now (uid %s), not of v1's releases", ref, u.GetUID())
	return nil, false, nil
}

func (r *rollback) reinstallRelease(ctx context.Context, sc *steps.Context, h HelmClient, rr state.ReleaseRecord, csvs map[string]string) error {
	name := fmt.Sprintf("%s/%s", rr.Namespace, rr.Name)
	rel := r.o.Export.Release(rr.Namespace, rr.Name, rr.Revision)
	if rel == nil {
		return fmt.Errorf("the export has no revision %d of the v1 release %s", rr.Revision, name)
	}
	original := make(map[types.UID]bool)
	for _, s := range rr.Records {
		original[s.UID] = true
	}
	last, err := r.cleanRecords(ctx, sc, rr, original)
	if err != nil {
		return err
	}
	src, opts, err := r.replay(ctx, sc, rel, csvs)
	if err != nil {
		return err
	}
	if err := waitNamespacesDeleted(ctx, sc, rel); err != nil {
		return err
	}
	switch {
	case last == nil:
		res, err := h.Install(ctx, src, opts)
		if err != nil {
			return err
		}
		sc.Out.Actionf("install release %s (%s %s) from the export of revision %d: revision %d", name, rr.Chart, rr.Version, rr.Revision, res.Record.Revision)
	case !original[last.Secret.UID]:
		sc.Out.Actionf("release %s: reinstalled earlier, revision %d", name, last.Revision)
	default:
		missing, err := missingObjects(ctx, sc.Client, rel)
		if err != nil {
			return err
		}
		if len(missing) == 0 {
			sc.Out.Actionf("release %s: intact, revision %d", name, last.Revision)
			return nil
		}
		res, err := h.Upgrade(ctx, src, opts)
		if err != nil {
			return err
		}
		sc.Out.Actionf("upgrade release %s to itself, revision %d, to recreate %s", name, res.Record.Revision, summarize(missing))
	}
	return nil
}

// replay returns the chart and the options that replay rel.
func (r *rollback) replay(ctx context.Context, sc *steps.Context, rel *release.Release, csvs map[string]string) (helmx.ChartSource, helmx.InstallOpts, error) {
	ch, err := replayChart(rel)
	if err != nil {
		return helmx.ChartSource{}, helmx.InstallOpts{}, err
	}
	if err := checkRecordSize(rel, ch); err != nil {
		return helmx.ChartSource{}, helmx.InstallOpts{}, err
	}
	pr, err := r.postRenderer(ctx, sc, rel, csvs)
	if err != nil {
		return helmx.ChartSource{}, helmx.InstallOpts{}, err
	}
	return helmx.ChartSource{Chart: ch}, helmx.InstallOpts{
		Release:       rel.Name,
		Namespace:     rel.Namespace,
		Values:        rel.Config,
		PostRender:    pr,
		TakeOwnership: true,
		DisableHooks:  true,
		Timeout:       r.o.installTimeout(),
	}, nil
}

// cleanRecords deletes the records of rr's release that an interrupted
// rollback left pending or failed, and returns the latest record left, nil
// for none. It refuses when a release of another chart has the name: the
// v2 release must be gone first.
func (r *rollback) cleanRecords(ctx context.Context, sc *steps.Context, rr state.ReleaseRecord, original map[types.UID]bool) (*helmx.Record, error) {
	records, err := helmx.Records(ctx, sc.Client, rr.Namespace, rr.Name)
	if err != nil {
		return nil, err
	}
	var kept []helmx.Record
	for _, rec := range records {
		if !rec.IsV1() {
			return nil, fmt.Errorf("the release %s/%s is of chart %s %s, not v1's: it must be uninstalled first (step %s)", rr.Namespace, rr.Name, rec.Chart, rec.Version, StepUninstallCore)
		}
		if original[rec.Secret.UID] || rec.Status == release.StatusDeployed.String() {
			kept = append(kept, rec)
			continue
		}
		uid := rec.Secret.UID
		s := &unstructured.Unstructured{}
		s.SetGroupVersionKind(schemaV1(kindSecret))
		s.SetNamespace(rec.Secret.Namespace)
		s.SetName(rec.Secret.Name)
		if err := sc.Client.Delete(ctx, s, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
			return nil, fmt.Errorf("delete the %s record of %s/%s, revision %d: %w", rec.Status, rr.Namespace, rr.Name, rec.Revision, err)
		}
		sc.Out.Actionf("delete the %s record of %s/%s, revision %d, an interrupted rollback left", rec.Status, rr.Namespace, rr.Name, rec.Revision)
	}
	if len(kept) == 0 {
		return nil, nil //nolint:nilnil // no record is no error.
	}
	return &kept[len(kept)-1], nil
}

// missingObjects returns the objects of rel's manifest that don't exist.
func missingObjects(ctx context.Context, c client.Reader, rel *release.Release) ([]string, error) {
	objs, err := helmx.DecodeManifest(rel.Manifest)
	if err != nil {
		return nil, fmt.Errorf("decode the manifest of %s/%s: %w", rel.Namespace, rel.Name, err)
	}
	var missing []string
	for _, o := range objs {
		gvk := schema.FromAPIVersionAndKind(o.GetAPIVersion(), o.GetKind())
		ns := o.GetNamespace()
		if ns == "" {
			ns = rel.Namespace
		}
		_, err := kube.Get(ctx, c, gvk, ns, o.GetName())
		if err == nil {
			continue
		}
		if ignoreGone(err) != nil {
			return nil, fmt.Errorf("read %s %s: %w", o.GetKind(), o.GetName(), err)
		}
		missing = append(missing, o.GetKind()+" "+o.GetName())
	}
	return missing, nil
}

func summarize(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}

// waitNamespacesDeleted waits for the namespaces that rel renders, or
// renders objects in, to be gone when they are being deleted: switch's
// remove-v1-release deletes everest-olm and everest-monitoring, and Helm
// can create neither them nor what goes in them until they are.
func waitNamespacesDeleted(ctx context.Context, sc *steps.Context, rel *release.Release) error {
	objs, err := helmx.DecodeManifest(rel.Manifest)
	if err != nil {
		return fmt.Errorf("decode the manifest of %s/%s: %w", rel.Namespace, rel.Name, err)
	}
	var names []string
	for _, o := range objs {
		ns := o.GetNamespace()
		if o.GetKind() == kindNamespace && o.GetAPIVersion() == "v1" {
			ns = o.GetName()
		}
		if ns != "" && !slices.Contains(names, ns) {
			names = append(names, ns)
		}
	}
	slices.Sort(names)
	terminating := func(ctx context.Context) ([]string, error) {
		var out []string
		for _, name := range names {
			ns := &corev1.Namespace{}
			err := sc.Client.Get(ctx, types.NamespacedName{Name: name}, ns)
			if ignoreGone(err) != nil {
				return nil, fmt.Errorf("read the namespace %s: %w", name, err)
			}
			if err == nil && ns.DeletionTimestamp != nil {
				out = append(out, name)
			}
		}
		return out, nil
	}
	left, err := terminating(ctx)
	if err != nil || len(left) == 0 {
		return err
	}
	what := fmt.Sprintf("the namespaces %s to finish terminating", strings.Join(left, ", "))
	return steps.WaitFor(ctx, sc, what, namespaceTimeout, poll, func(ctx context.Context) (bool, string, error) {
		left, err := terminating(ctx)
		return len(left) == 0, strings.Join(left, ", "), err
	})
}
