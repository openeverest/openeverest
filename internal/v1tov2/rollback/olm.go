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
	"maps"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// OLM's kinds.
func olmGVK(kind string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: kind}
}

// csvSucceeded is the phase of an installed ClusterServiceVersion.
const csvSucceeded = "Succeeded"

// olmNamespaceTimeout is how much longer the wait for OLM's operators
// is for each DB namespace after the first.
const olmNamespaceTimeout = 3 * time.Minute

// DefaultOLMSettle is how long an InstallPlan must stay as it is before
// approve-installplans approves it: OLM may still be updating it as the
// last Subscriptions appear.
const DefaultOLMSettle = 10 * time.Second

// olmStuckAfter is how long a Subscription condition that says OLM can't
// install has to hold before the wait stops: both hold for a while when
// OLM's catalog is starting.
const olmStuckAfter = 3 * time.Minute

// olmTimeout bounds the wait for OLM to install the operators of
// namespaces DB namespaces.
func olmTimeout(namespaces int) time.Duration {
	return csvTimeout + time.Duration(max(namespaces-1, 0))*olmNamespaceTimeout
}

// olmNamespace is what approve-installplans waits for in a DB namespace.
type olmNamespace struct {
	rec      state.OLMRecord
	expected []string
	others   map[string][]string
	// settle is how long the InstallPlan to approve must stay as it is.
	settle time.Duration
	// candidate is the InstallPlan to approve, by name and resource
	// version, and since when it is.
	candidate, candidateVersion string
	candidateSince              time.Time
}

// approveInstallPlans has OLM install, in each DB namespace, the operators
// at the versions v1 ran: while those CSVs haven't all succeeded, it
// approves, one at a time, the InstallPlan OLM made for all the
// Subscriptions, if its CSVs are all among those, as the DB namespaces'
// post-install hook would (see olmNamespace.approve), and waits for the
// CSVs to succeed, in every namespace at once. Any other InstallPlan is left unapproved, and reported. It stops
// early when a Subscription says OLM can't resolve or reach its catalog,
// or when OLM failed an InstallPlan of v1's operators: as it does when it
// refuses to put a CRD back at v1's version, which would make custom
// resources invalid or lose a stored version.
func (r *rollback) approveInstallPlans(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	var namespaces []*olmNamespace
	for _, o := range l.OLM {
		var expected []string
		for _, s := range o.Subscriptions {
			if csv := ranCSV(o, s); csv != "" && !slices.Contains(expected, csv) {
				expected = append(expected, csv)
			}
		}
		if len(expected) > 0 {
			slices.Sort(expected)
			namespaces = append(namespaces, &olmNamespace{rec: o, expected: expected, others: make(map[string][]string), settle: r.o.olmSettle()})
		}
	}
	if len(namespaces) == 0 {
		return nil
	}
	what := fmt.Sprintf("OLM to install v1's operators in %d namespaces", len(namespaces))
	err = steps.WaitFor(ctx, sc, what, olmTimeout(len(namespaces)), poll, func(ctx context.Context) (bool, string, error) {
		var status []string
		for _, n := range namespaces {
			pending, err := n.install(ctx, sc)
			if err != nil {
				return false, "", err
			}
			if pending != "" {
				status = append(status, n.rec.Namespace+": "+pending)
			}
		}
		return len(status) == 0, strings.Join(status, "; "), nil
	})
	for _, n := range namespaces {
		for _, name := range slices.Sorted(maps.Keys(n.others)) {
			sc.Out.Actionf("left unapproved: InstallPlan %s/%s for %s, which v1 didn't run", n.rec.Namespace, name, strings.Join(n.others[name], ", "))
		}
	}
	return err
}

// install returns the CSVs of n that haven't succeeded yet, "" for none,
// and approves n's InstallPlans while there are some. Once they all
// have, it approves nothing: v1 may have left a pending InstallPlan for
// the CSVs it runs, which OLM would replay, changing their RBAC. Its
// error stops the wait when OLM can't install them.
func (n *olmNamespace) install(ctx context.Context, sc *steps.Context) (string, error) {
	pending, missing, err := pendingCSVs(ctx, sc, n.rec.Namespace, n.expected)
	if err != nil || len(pending) == 0 {
		return "", err
	}
	// Once every CSV exists, the plan that creates them is approved: any
	// other pending plan is one OLM superseded or v1 left, which OLM would
	// replay or fail.
	if len(missing) > 0 {
		if err := n.approve(ctx, sc, missing); err != nil {
			return "", err
		}
	}
	if err := subscriptionsStuck(ctx, sc, n.rec); err != nil {
		return "", steps.StopWaiting(err)
	}
	if err := failedPlan(ctx, sc, n.rec.Namespace, n.expected); err != nil {
		return "", steps.StopWaiting(err)
	}
	return strings.Join(pending, ", "), nil
}

// subscriptionsStuck returns an error when a Subscription of o has said
// for olmStuckAfter that OLM can't resolve it or reach its catalog, or at
// all that OLM failed its InstallPlan.
func subscriptionsStuck(ctx context.Context, sc *steps.Context, o state.OLMRecord) error {
	for _, s := range o.Subscriptions {
		sub, err := kube.Get(ctx, sc.Client, olmGVK("Subscription"), s.Namespace, s.Name)
		if ignoreGone(err) != nil {
			return fmt.Errorf("read Subscription %s/%s: %w", s.Namespace, s.Name, err)
		}
		if err != nil {
			continue
		}
		conditions, _, _ := unstructured.NestedSlice(sub.Object, "status", "conditions")
		for _, c := range conditions {
			cond, _ := c.(map[string]any)
			typ, _ := cond["type"].(string)
			if (typ != "ResolutionFailed" && typ != "CatalogSourcesUnhealthy" && typ != installPlanFailed) || cond["status"] != "True" {
				continue
			}
			since, _ := cond["lastTransitionTime"].(string)
			at, err := time.Parse(time.RFC3339, since)
			if typ != installPlanFailed && (err != nil || time.Since(at) < olmStuckAfter) {
				continue
			}
			msg, _ := cond["message"].(string)
			fix := "Fix OLM's catalog"
			if typ == installPlanFailed {
				fix = "Fix what OLM reports, delete the failed InstallPlan so that OLM makes another"
			}
			return fmt.Errorf("OLM can't install the Subscription %s/%s: %s since %s: %s. %s, then run rollback again",
				s.Namespace, s.Name, typ, since, msg, fix,
			)
		}
	}
	return nil
}

// installPlanFailed is the type of the Subscription condition that says
// OLM failed its InstallPlan.
const installPlanFailed = "InstallPlanFailed"

// failedPlan returns an error, with OLM's message, when an InstallPlan of
// namespace for CSVs all among expected failed.
func failedPlan(ctx context.Context, sc *steps.Context, namespace string, expected []string) error {
	plans, err := kube.List(ctx, sc.Client, olmGVK("InstallPlan"), namespace)
	if err != nil {
		return err
	}
	for i := range plans {
		p := &plans[i]
		csvs, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "clusterServiceVersionNames")
		if phase, _, _ := unstructured.NestedString(p.Object, "status", "phase"); phase != "Failed" ||
			len(csvs) == 0 || slices.ContainsFunc(csvs, func(c string) bool { return !slices.Contains(expected, c) }) {
			continue
		}
		msg, _, _ := unstructured.NestedString(p.Object, "status", "message")
		if msg == "" {
			msg = "no message"
		}
		conditions, _, _ := unstructured.NestedSlice(p.Object, "status", "conditions")
		for _, c := range conditions {
			cond, _ := c.(map[string]any)
			if cond["type"] == "Installed" && cond["status"] == "False" {
				reason, _ := cond["reason"].(string)
				m, _ := cond["message"].(string)
				msg = strings.TrimPrefix(reason+": "+m, ": ")
			}
		}
		return fmt.Errorf("OLM failed the InstallPlan %s/%s for %s: %s. Fix what OLM reports, delete that InstallPlan so that OLM makes another, "+
			"then run rollback again", namespace, p.GetName(), strings.Join(csvs, ", "), msg,
		)
	}
	return nil
}

// approve approves one InstallPlan of n at a time, as v1's hook does: once
// no approved one is still running, the newest pending one whose CSVs are
// all among n's expected and include every one of missing, those not
// created yet, once it has stayed as it is for n.settle. OLM resolves a namespace
// again as each Subscription appears, and makes a new InstallPlan each
// time, and updates the current one: approving one it superseded, or one
// it is still updating, installs CSVs that no Subscription references,
// and OLM then fails to resolve the namespace for good. Any pending
// InstallPlan with other CSVs is added to n.others.
func (n *olmNamespace) approve(ctx context.Context, sc *steps.Context, missing []string) error {
	plans, err := kube.List(ctx, sc.Client, olmGVK("InstallPlan"), n.rec.Namespace)
	if err != nil {
		return err
	}
	var candidate *unstructured.Unstructured
	for i := range plans {
		p := &plans[i]
		phase, _, _ := unstructured.NestedString(p.Object, "status", "phase")
		if approved, _, _ := unstructured.NestedBool(p.Object, "spec", "approved"); approved {
			if phase != "Complete" && phase != "Failed" {
				return nil // one at a time
			}
			continue
		}
		csvs, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "clusterServiceVersionNames")
		if len(csvs) == 0 || slices.ContainsFunc(csvs, func(c string) bool { return !slices.Contains(n.expected, c) }) {
			n.others[p.GetName()] = csvs
			continue
		}
		covers := !slices.ContainsFunc(missing, func(c string) bool { return !slices.Contains(csvs, c) })
		if covers && (candidate == nil || newer(p, candidate)) {
			candidate = p
		}
	}
	if !n.settled(candidate) {
		return nil
	}
	csvs, _, _ := unstructured.NestedStringSlice(candidate.Object, "spec", "clusterServiceVersionNames")
	if err := jsonPatch(ctx, sc, candidate, []map[string]any{testUID(candidate.GetUID()), addOp("/spec/approved", true)}); err != nil {
		return err
	}
	sc.Out.Actionf("approve %s for %s", kube.RefOf(candidate), strings.Join(csvs, ", "))
	return nil
}

// settled reports whether the InstallPlan candidate, nil for none, has
// stayed as it is for n.settle.
func (n *olmNamespace) settled(candidate *unstructured.Unstructured) bool {
	if candidate == nil {
		n.candidate = ""
		return false
	}
	if candidate.GetName() != n.candidate || candidate.GetResourceVersion() != n.candidateVersion {
		n.candidate, n.candidateVersion, n.candidateSince = candidate.GetName(), candidate.GetResourceVersion(), time.Now()
	}
	return time.Since(n.candidateSince) >= n.settle
}

// newer reports whether OLM made the InstallPlan a after b.
func newer(a, b *unstructured.Unstructured) bool {
	at, bt := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if !at.Equal(&bt) {
		return bt.Before(&at)
	}
	return a.GetName() > b.GetName()
}

// pendingCSVs returns the CSVs of csvs in namespace that haven't
// succeeded, with their phase, and those not created yet.
func pendingCSVs(ctx context.Context, sc *steps.Context, namespace string, csvs []string) ([]string, []string, error) {
	var pending, missing []string
	for _, name := range csvs {
		csv, err := kube.Get(ctx, sc.Client, olmGVK("ClusterServiceVersion"), namespace, name)
		if ignoreGone(err) != nil {
			return nil, nil, fmt.Errorf("read ClusterServiceVersion %s/%s: %w", namespace, name, err)
		}
		phase := "not created yet"
		if err == nil {
			if phase, _, _ = unstructured.NestedString(csv.Object, "status", "phase"); phase == "" {
				phase = "no phase yet"
			}
		} else {
			missing = append(missing, name)
		}
		if phase != csvSucceeded {
			pending = append(pending, name+": "+phase)
		}
	}
	return pending, missing, nil
}

// ranCSV returns the CSV v1 ran for the Subscription s of o: the one it had
// installed, or, when OLM ran a CSV for it without ever recording it on the
// Subscription, as it does when it reports the CSV "exists and is not
// referenced by a subscription", the only recorded CSV named after s, as OLM
// names a package's CSVs and v1 its Subscriptions, that had succeeded.
func ranCSV(o state.OLMRecord, s state.SubscriptionRecord) string {
	if s.InstalledCSV != "" {
		return s.InstalledCSV
	}
	var ran string
	for _, c := range o.CSVs {
		if strings.HasPrefix(c.Name, s.Name+".v") && o.CSVPhases[c.Name] == csvSucceeded {
			if ran != "" {
				return ""
			}
			ran = c.Name
		}
	}
	return ran
}
