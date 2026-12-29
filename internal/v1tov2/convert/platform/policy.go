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

package platform

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// v1's RBAC resources, from pkg/rbac on the v1.x branch.
const (
	v1Namespaces              = "namespaces"
	v1DatabaseEngines         = "database-engines"
	v1DatabaseClusters        = "database-clusters"
	v1DatabaseClusterBackups  = "database-cluster-backups"
	v1DatabaseClusterRestores = "database-cluster-restores"
	v1DatabaseClusterCreds    = "database-cluster-credentials"
	v1BackupStorages          = "backup-storages"
	v1MonitoringInstances     = "monitoring-instances"
	v1PodSchedulingPolicies   = "pod-scheduling-policies"
	v1LoadBalancerConfigs     = "load-balancer-configs"
	v1DataImporters           = "data-importers"
	v1DataImportJobs          = "data-import-jobs"
	v1SplitHorizonDNSConfigs  = "enginefeatures/split-horizon-dns-configs"
)

const (
	// localCluster is the name v2 gives the cluster it runs in.
	localCluster = "main"
	// commentPrefix starts the comments the translation writes.
	commentPrefix = "# openeverest-v1-to-v2: "
	// policyField is the field notes on the policy are about.
	policyField = "data[" + PolicyKey + "]"
)

var (
	// v1TermRegex is what v1 allowed in each value of a rule.
	v1TermRegex = regexp.MustCompile(`^[/*_:.@+a-zA-Z0-9-]+$`)
	// nameSegmentRegex is what a segment of an object can be made of to
	// match a Kubernetes name, besides the '*'.
	nameSegmentRegex = regexp.MustCompile(`^[a-z0-9*-]+$`)
)

// v1Resource is an RBAC resource of v1, and what it becomes in v2.
type v1Resource struct {
	name string
	// namespaced is whether v1 names its objects namespace/name, rather
	// than name.
	namespaced bool
	// v2 is its v2 equivalent, empty if v2 has none.
	v2 string
	// gone says why v2 has no equivalent.
	gone string
	// checked are the actions v1 checks on it, nil for create, read,
	// update and delete.
	checked []string
}

// v1Resources returns v1's RBAC resources.
func v1Resources() []v1Resource {
	return []v1Resource{
		{name: v1Namespaces, v2: rbac.ResourceNamespaces, checked: []string{rbac.ActionRead}},
		{name: v1DatabaseEngines, namespaced: true, v2: rbac.ResourceProviders, checked: []string{rbac.ActionRead, rbac.ActionUpdate}},
		{name: v1DatabaseClusters, namespaced: true, v2: rbac.ResourceInstances},
		{name: v1DatabaseClusterBackups, namespaced: true, v2: rbac.ResourceBackups},
		{name: v1DatabaseClusterRestores, namespaced: true, v2: rbac.ResourceRestores},
		{name: v1DatabaseClusterCreds, namespaced: true, v2: rbac.ResourceInstances, checked: []string{rbac.ActionRead}},
		{name: v1BackupStorages, namespaced: true, v2: rbac.ResourceBackupStorages},
		{name: v1MonitoringInstances, namespaced: true, v2: rbac.ResourceMonitoringDestinations},
		{name: v1PodSchedulingPolicies, gone: "v2 has no pod scheduling policies"},
		{name: v1LoadBalancerConfigs, gone: "v2 has no load balancer configs"},
		{name: v1DataImporters, gone: "v2 has no data importers"},
		{name: v1DataImportJobs, namespaced: true, gone: "v2 has no data import jobs"},
		{name: v1SplitHorizonDNSConfigs, namespaced: true, gone: "v2 has no split-horizon DNS"},
	}
}

func (r v1Resource) arity() int {
	if r.namespaced {
		return 2
	}
	return 1
}

// v1Actions returns the actions v1 checks.
func v1Actions() []string {
	return []string{rbac.ActionCreate, rbac.ActionRead, rbac.ActionUpdate, rbac.ActionDelete}
}

// checks returns the actions v1 checks on r.
func (r v1Resource) checks() []string {
	if r.checked != nil {
		return r.checked
	}
	return v1Actions()
}

// policyLine is a line of a v1 policy.
type policyLine struct {
	// n is the line's number, from 1.
	n int
	// text is the line as written.
	text string
	// rule is the values of a p line after the "p": subject, resource,
	// action and object. It is nil for any other line.
	rule []string
	// role is the role a g line assigns, empty for any other line.
	role string
}

// parseV1Policy reads a v1 policy the way v1 loaded it: a line is a
// comma-separated list whose first value is "p" or "g"; empty lines and
// lines that start with "#" are skipped.
func parseV1Policy(text string) ([]policyLine, error) {
	var lines []policyLine
	for i, text := range strings.Split(text, "\n") {
		line := policyLine{n: i + 1, text: text}
		if text == "" || strings.HasPrefix(text, "#") {
			lines = append(lines, line)
			continue
		}
		r := csv.NewReader(strings.NewReader(text))
		r.Comment = '#'
		r.TrimLeadingSpace = true
		values, err := r.Read()
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line.n, err)
		}
		switch {
		case len(values) > 0 && values[0] == "p":
			if len(values) != 5 { //nolint:mnd // p, then subject, resource, action and object
				return nil, fmt.Errorf("line %d: a rule has 4 values after the p, this one has %d", line.n, len(values)-1)
			}
			line.rule = values[1:]
		case len(values) > 0 && values[0] == "g":
			if len(values) < 3 { //nolint:mnd // g, then a member and a role
				return nil, fmt.Errorf("line %d: a role assignment has a member and a role after the g", line.n)
			}
			line.role = values[2]
		default:
			return nil, fmt.Errorf("line %d: a line starts with p or g", line.n)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// validateV1 rejects a policy v1 rejects: v1's server doesn't load it, so
// it enforces an earlier policy, or doesn't start.
func validateV1(lines []policyLine) error {
	roles := make(map[string]bool)
	for _, l := range lines {
		if l.role != "" {
			roles[l.role] = true
		}
	}
	for _, l := range lines {
		if l.rule == nil {
			continue
		}
		for _, value := range l.rule {
			if !v1TermRegex.MatchString(value) {
				return fmt.Errorf("line %d: invalid value %q", l.n, value)
			}
		}
		subject, resource := l.rule[0], l.rule[1]
		if strings.HasPrefix(subject, common.EverestRBACRolePrefix) && subject != common.EverestAdminRole && !roles[subject] {
			return fmt.Errorf("line %d: role %q is assigned to no one", l.n, subject)
		}
		if _, ok := lookupV1Resource(resource); resource != "*" && !ok {
			return fmt.Errorf("line %d: unknown resource %q", l.n, resource)
		}
	}
	return nil
}

// IsV1Policy reports whether text is an RBAC policy of OpenEverest 1.x: v1
// would load it, and it names only v1's resources, at least one of which
// OpenEverest 2 doesn't have under that name (namespaces and
// backup-storages are in both). openeverest-v1-to-v2 converts such a
// policy. The CLI's settings rbac validate says so instead of listing the
// resources v2 doesn't know. Lines may end in CRLF, as in a file saved on
// Windows.
func IsV1Policy(text string) bool {
	lines, err := parseV1Policy(strings.ReplaceAll(text, "\r\n", "\n"))
	if err != nil || validateV1(lines) != nil {
		return false
	}
	v1Only := false
	for _, l := range lines {
		if l.rule == nil || l.rule[1] == "*" {
			continue
		}
		r, ok := lookupV1Resource(l.rule[1])
		if !ok {
			return false
		}
		if r.v2 != r.name {
			v1Only = true
		}
	}
	return v1Only
}

func lookupV1Resource(name string) (v1Resource, bool) {
	for _, r := range v1Resources() {
		if r.name == name {
			return r, true
		}
	}
	return v1Resource{}, false
}

// grant is a v2 rule.
type grant struct {
	subject, resource, action, object string
}

func (g grant) String() string {
	return "p, " + g.subject + ", " + g.resource + ", " + g.action + ", " + g.object
}

// outcome is what a v1 rule becomes.
type outcome struct {
	grants []grant
	// changes are what the user should know about grants.
	changes []string
	// lost are what v1 allowed and the grants don't, when the rule is
	// translated but not all of it.
	lost []string
	// drop says why the rule is kept as a comment, when it is.
	drop string
	// redundant is set when a rule kept as a comment loses nothing.
	redundant bool
}

// lineNote is a note about a line of the v1 policy.
type lineNote struct {
	line    policyLine
	message string
}

// translation is a v1 policy translated for v2.
type translation struct {
	text    string
	dropped []lineNote
	changed []lineNote
	// starActions is set when a '*' action was expanded into the actions
	// it allowed in v1.
	starActions bool
}

type translator struct {
	providers map[inventory.Engine]string
	// emitted are the grants written so far, each written once.
	emitted map[grant]bool
	out     []string
	result  translation
}

// translatePolicy translates a v1 policy for v2. The two share Casbin's
// model, `p, subject, resource, action, object` matched with globMatch, but
// not the resources, nor the objects: v1 names an object namespace/name,
// or name for the resources that aren't namespaced, and v2 puts the
// cluster first, cluster/namespace/name or cluster/name. A rule is
// translated so that it allows in v2 what it allowed in v1, and no more:
//
//   - each resource becomes its v2 equivalent, and a rule on a resource v2
//     doesn't have is kept as a comment;
//   - the '*' resource, which v2 also has but which would grant every
//     resource v2 added, becomes the v1 resources it covered, one by one;
//   - an action pattern becomes the actions v1 checks that it matches, one
//     by one, and one that matches them all also allows read-events. It
//     never becomes '*', which in v2 allows every action v2 has or adds
//     later: on instances, reading the credentials, which v1 granted on a
//     resource of its own;
//   - on database-engines, only read is kept: v1's update upgraded an
//     engine's operator in one namespace, and v2's providers are
//     cluster-wide;
//   - a rule that matched nothing in v1, or that v2's grammar can't express,
//     such as one with two '*' in a segment, is kept as a comment.
//
// v2 also checks grants v1 didn't have, mostly reads of the classes an
// object names. They are added next to the rule that needs them, on
// Secrets only as far as the rule names its objects: create, update and
// delete on the Secrets a wildcard matches would reach other credentials.
//
// translatePolicy fails on a policy v1 rejects. Comments, empty lines and
// role assignments are kept as written.
func translatePolicy(text string, providers map[inventory.Engine]string) (translation, error) {
	lines, err := parseV1Policy(text)
	if err != nil {
		return translation{}, err
	}
	if err := validateV1(lines); err != nil {
		return translation{}, err
	}
	t := &translator{providers: providers, emitted: make(map[grant]bool)}
	for _, l := range lines {
		if l.rule == nil {
			t.out = append(t.out, l.text)
			continue
		}
		t.translate(l)
	}
	t.result.text = strings.Join(t.out, "\n")
	return t.result, nil
}

func (t *translator) translate(l policyLine) {
	o := t.translateRule(l.rule)
	if o.drop != "" {
		t.out = append(t.out, commentPrefix+o.drop, "# "+l.text)
		if o.redundant {
			t.result.changed = append(t.result.changed, lineNote{line: l, message: o.drop + "; kept as a comment"})
		} else {
			t.result.dropped = append(t.result.dropped, lineNote{line: l, message: o.drop + "; kept as a comment"})
		}
		return
	}
	for _, g := range o.grants {
		if !t.emitted[g] {
			t.emitted[g] = true
			t.out = append(t.out, g.String())
		}
	}
	for _, c := range o.changes {
		t.result.changed = append(t.result.changed, lineNote{line: l, message: c})
	}
	for _, c := range o.lost {
		t.result.dropped = append(t.result.dropped, lineNote{line: l, message: c})
	}
	t.addFor(l, o.grants)
}

// addFor writes, after the grants a v1 rule l became, the grants v2 also
// checks for what they allow and that aren't written yet, and notes them
// and those it withholds.
func (t *translator) addFor(l policyLine, grants []grant) {
	var added []addition
	var withheld []string
	for _, g := range grants {
		adds, notAdded := additions(g)
		for _, a := range adds {
			if !t.emitted[a.grant] {
				t.emitted[a.grant] = true
				added = append(added, a)
			}
		}
		for _, n := range notAdded {
			if !slices.Contains(withheld, n.String()) {
				withheld = append(withheld, n.String())
			}
		}
	}
	if len(withheld) > 0 {
		t.result.dropped = append(t.result.dropped, lineNote{line: l, message: fmt.Sprintf(
			"not added %s: on a wildcard object they would cover every labelled Secret it matches, monitoring credentials and CA bundles"+
				" included, so only read and use are added; grant the Secrets this subject must create, update or delete by hand",
			strings.Join(quoteAll(withheld), ", "),
		)})
	}
	if len(added) == 0 {
		return
	}
	t.out = append(t.out, commentPrefix+"added: v2 also checks these for what the rules above allow")
	var whys []string
	byWhy := make(map[string][]string)
	for _, a := range added {
		t.out = append(t.out, a.grant.String())
		if _, ok := byWhy[a.why]; !ok {
			whys = append(whys, a.why)
		}
		byWhy[a.why] = append(byWhy[a.why], fmt.Sprintf("%q", a.grant.String()))
	}
	for _, why := range whys {
		t.result.changed = append(t.result.changed, lineNote{line: l, message: fmt.Sprintf("added %s: %s", strings.Join(byWhy[why], ", "), why)})
	}
}

func (t *translator) translateRule(rule []string) outcome {
	subject, resource, action, object := rule[0], rule[1], rule[2], rule[3]
	if subject == common.EverestAdminRole {
		return outcome{drop: "role:admin is built into v2 and allows every action on every resource", redundant: true}
	}
	if slices.ContainsFunc(rule[1:], func(v string) bool { return strings.Contains(v, "**") }) {
		return outcome{drop: "v2 has no '**': a '*' matches within one segment only, so rewrite it by hand"}
	}
	segments := strings.Split(object, "/")
	resources := matchV1Resources(resource, len(segments))
	if len(resources) == 0 {
		return outcome{drop: fmt.Sprintf("it matched no object in v1, as %s", objectFormat(resource))}
	}
	actions := matchV1Actions(action)
	if len(actions) == 0 {
		return outcome{drop: "it matched no action in v1, which checks create, read, update and delete"}
	}
	if reason := unmatchableSegment(segments); reason != "" {
		return outcome{drop: reason}
	}
	if resource != "*" {
		return t.translateResource(resources[0], subject, actions, segments)
	}
	return t.translateEveryResource(resources, subject, actions, segments)
}

// translateEveryResource translates a rule on the '*' resource into
// rules on the v2 equivalents of the v1 resources it covered.
func (t *translator) translateEveryResource(resources []v1Resource, subject string, actions, segments []string) outcome {
	var o outcome
	var gone, partial []string
	covered := make([]string, 0, len(resources))
	for _, r := range resources {
		covered = append(covered, r.name)
		ro := t.translateResource(r, subject, actions, segments)
		switch {
		case ro.drop == "":
			o.grants = append(o.grants, ro.grants...)
			o.changes = append(o.changes, ro.changes...)
			o.lost = append(o.lost, ro.lost...)
		case r.gone != "":
			gone = append(gone, r.name)
		case len(intersect(actions, r.checks())) == 0:
			// The rule covered no action v1 checks on r.
		default:
			partial = append(partial, r.name+": "+ro.drop)
		}
	}
	if len(o.grants) == 0 {
		if len(partial) > 0 {
			return outcome{drop: strings.Join(partial, "; ")}
		}
		return outcome{drop: "none of the v1 resources it covered has a v2 equivalent"}
	}
	msg := fmt.Sprintf("the '*' resource covered the v1 resources %s, and became their v2 equivalents, so it grants none of the resources v2 added",
		strings.Join(covered, ", "),
	)
	if len(gone) > 0 {
		msg += fmt.Sprintf("; %s have no v2 equivalent", strings.Join(gone, ", "))
	}
	if len(partial) > 0 {
		msg += "; " + strings.Join(partial, "; ")
	}
	o.changes = append(o.changes, msg)
	return o
}

func (t *translator) translateResource(r v1Resource, subject string, actions, segments []string) outcome {
	if r.gone != "" {
		return outcome{drop: r.gone}
	}
	var o outcome
	var objects []string
	switch r.name {
	case v1Namespaces:
		objects = []string{localCluster + "/" + segments[0]}
	case v1DatabaseEngines:
		objects, o.changes, o.drop = t.providerObjects(segments[0], segments[1])
		if o.drop != "" {
			return o
		}
	default:
		objects = []string{localCluster + "/" + segments[0] + "/" + segments[1]}
	}
	v2Actions, change, lost := t.v2Actions(r, actions)
	if len(v2Actions) == 0 {
		if lost != "" {
			return outcome{drop: lost}
		}
		return outcome{drop: fmt.Sprintf("v1 checks only %s on %s", strings.Join(r.checks(), " and "), r.name)}
	}
	if change != "" {
		o.changes = append(o.changes, change)
	}
	if lost != "" {
		o.lost = append(o.lost, lost)
	}
	for _, object := range objects {
		for _, action := range v2Actions {
			o.grants = append(o.grants, grant{subject: subject, resource: r.v2, action: action, object: object})
		}
	}
	return o
}

// v2Actions returns the v2 actions of a rule on r that allows actions,
// the v1 actions its pattern matches; what to note about them; and what v1
// allowed that they don't. They are never '*': in v2, '*' also allows
// every action v2 adds, now or later.
func (t *translator) v2Actions(r v1Resource, actions []string) ([]string, string, string) {
	all := len(actions) == len(v1Actions())
	checked := intersect(actions, r.checks())
	if len(checked) == 0 {
		return nil, "", ""
	}
	switch r.name {
	case v1DatabaseClusterCreds:
		return []string{rbac.ActionReadConnection}, "", ""
	case v1DatabaseEngines:
		var out []string
		if slices.Contains(checked, rbac.ActionRead) {
			out = append(out, rbac.ActionRead)
			if all {
				t.result.starActions = true
				out = append(out, rbac.ActionReadEvents)
			}
		}
		var lost string
		if slices.Contains(checked, rbac.ActionUpdate) {
			lost = fmt.Sprintf("v1's update on %s upgraded an engine's operator in a namespace; v2 has no such action, and its providers are"+
				" cluster-wide and installed with Helm, so only read is kept",
				v1DatabaseEngines,
			)
		}
		return out, "", lost
	}
	if !all {
		return checked, "", ""
	}
	t.result.starActions = true
	out := append(slices.Clone(checked), rbac.ActionReadEvents)
	if r.name == v1DatabaseClusters {
		return out, fmt.Sprintf("every action became %s: on instances, v2's '*' also allows %s, which v1 granted on %s",
			strings.Join(out, ", "), rbac.ActionReadConnection, v1DatabaseClusterCreds,
		), ""
	}
	return out, "", ""
}

// intersect returns the values of a that are in b, in a's order.
func intersect(a, b []string) []string {
	var out []string
	for _, v := range a {
		if slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

func quoteAll(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, fmt.Sprintf("%q", v))
	}
	return out
}

// providerObjects returns the objects of the v2 providers that take over
// the engines a v1 rule on database-engines matched in namespace, the
// changes to note, and why there are none, if there are none.
func (t *translator) providerObjects(namespace, engine string) ([]string, []string, string) {
	var changes []string
	if namespace != "*" {
		changes = append(changes, "providers aren't namespaced in v2, so the rule covers them whatever the namespace")
	}
	if engine == "*" {
		return []string{localCluster + "/*"}, changes, ""
	}
	var objects, missing []string
	for _, e := range inventory.Engines() {
		if !globMatch(engine, e.OperatorName()) {
			continue
		}
		provider := t.providers[e]
		if provider == "" {
			missing = append(missing, e.OperatorName())
			continue
		}
		objects = append(objects, localCluster+"/"+provider)
		changes = append(changes, fmt.Sprintf("the engine %s is the provider %s in v2", e.OperatorName(), provider))
	}
	switch {
	case len(objects) == 0 && len(missing) == 0:
		return nil, nil, "it matched no engine in v1"
	case len(objects) == 0:
		return nil, nil, fmt.Sprintf("no v2 provider takes over %s", strings.Join(missing, ", "))
	case len(missing) > 0:
		changes = append(changes, fmt.Sprintf("no v2 provider takes over %s, so the rule doesn't cover it", strings.Join(missing, ", ")))
	}
	return objects, changes, ""
}

// matchV1Resources returns the v1 resources a rule on resource covers
// with an object of arity segments: a '*' doesn't match a '/', so a rule
// matches only objects with as many segments as its own.
func matchV1Resources(resource string, arity int) []v1Resource {
	var out []v1Resource
	for _, r := range v1Resources() {
		if (resource == "*" || resource == r.name) && r.arity() == arity {
			out = append(out, r)
		}
	}
	return out
}

func objectFormat(resource string) string {
	r, ok := lookupV1Resource(resource)
	switch {
	case !ok:
		return "its objects are name or namespace/name"
	case r.namespaced:
		return resource + " objects are namespace/name"
	default:
		return resource + " objects are name"
	}
}

// matchV1Actions returns the actions v1 checks that pattern matches.
func matchV1Actions(pattern string) []string {
	var out []string
	for _, a := range v1Actions() {
		if globMatch(pattern, a) {
			out = append(out, a)
		}
	}
	return out
}

// globMatch reports whether pattern matches name as v1's globMatch did,
// for the patterns v1 admits without '**': a '*' matches any run of
// characters but '/'.
func globMatch(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

// unmatchableSegment returns why no object of v1 matched an object with
// segments, or why v2 can't express it, and "" if neither. Every segment
// names a Kubernetes namespace or object: lowercase letters, digits and
// '-', starting and ending with a letter or digit.
func unmatchableSegment(segments []string) string {
	for _, s := range segments {
		switch {
		case s == "":
			return "v2 has no empty segment"
		case !nameSegmentRegex.MatchString(s):
			return fmt.Sprintf("names are lowercase letters, digits and '-', so %q matched no object in v1", s)
		case strings.Count(s, "*") > 1:
			return fmt.Sprintf("v2 allows one '*' per segment, and %q has more, so rewrite it by hand", s)
		}
		prefix, suffix, hasStar := strings.Cut(s, "*")
		if !hasStar {
			suffix = prefix
		}
		if strings.HasPrefix(prefix, "-") || strings.HasSuffix(suffix, "-") {
			return fmt.Sprintf("names start and end with a letter or digit, so %q matched no object in v1", s)
		}
	}
	return ""
}

// addition is a grant v2 checks for what another grant allows, where v1
// checked nothing.
type addition struct {
	grant grant
	why   string
}

// additions returns the grants v2 also checks for what g allows, and
// those it checks but that aren't added, on Secrets a wildcard matches.
func additions(g grant) ([]addition, []grant) {
	read := func(resource, why string) addition {
		return addition{grant: grant{subject: g.subject, resource: resource, action: rbac.ActionRead, object: localCluster + "/*"}, why: why}
	}
	writes := g.action == rbac.ActionCreate || g.action == rbac.ActionUpdate
	var out []addition
	var withheld []grant
	switch g.resource {
	case rbac.ResourceInstances:
		if writes {
			out = append(out,
				read(rbac.ResourceStorageClasses, "v2 checks it when an instance names a storage class, which v1 didn't check"),
				read(rbac.ResourceBackupClasses, "v2 checks it when an instance's backups name a backup class, which v1 didn't have"),
			)
		}
	case rbac.ResourceBackups:
		if g.action == rbac.ActionCreate {
			out = append(out, read(rbac.ResourceBackupClasses, "v2 checks it when a backup names a backup class, which v1 didn't have"))
		}
	case rbac.ResourceBackupStorages:
		if writes {
			out = append(out, read(rbac.ResourceBackupStorageClasses, "v2 checks it when a backup storage names its class, which v1 didn't have"))
		}
		adds, w := credentials(g, "backup storage")
		out, withheld = append(out, adds...), w
	case rbac.ResourceMonitoringDestinations:
		if writes {
			out = append(out, read(rbac.ResourceMonitoringClasses, "v2 checks it when a monitoring destination names its class, which v1 didn't have"))
		}
		adds, w := credentials(g, "monitoring destination")
		out, withheld = append(out, adds...), w
	}
	return out, withheld
}

// credentials returns the grants on Secrets that g, on a kind of object
// that takes credentials, needs in v2, and those it needs but that aren't
// added. v1 took the credentials inline; v2 keeps them in a labelled
// Secret the client writes and the object references, so creating or
// changing such an object needs the Secret too. The grants are on the same
// object, which for a v1 object carried over is its own Secret. On a
// wildcard object they would cover every labelled Secret it matches,
// monitoring credentials and CA bundles included, so there only read and
// use are added, which is what it takes to keep pointing the objects at
// their Secrets; create, update and delete are withheld.
func credentials(g grant, kind string) ([]addition, []grant) {
	var actions []string
	switch g.action {
	case rbac.ActionCreate, rbac.ActionUpdate:
		actions = []string{g.action, rbac.ActionRead, rbac.ActionUse}
	case rbac.ActionDelete:
		actions = []string{rbac.ActionDelete}
	}
	why := fmt.Sprintf("v2 keeps a %s's credentials in a Secret the client writes and the %s references, where v1 took them inline", kind, kind)
	wildcard := strings.Contains(g.object, "*")
	if wildcard {
		why += "; on a wildcard object only read and use, which cover every labelled Secret it matches"
	}
	out := make([]addition, 0, len(actions))
	var withheld []grant
	for _, action := range actions {
		s := grant{subject: g.subject, resource: rbac.ResourceSecrets, action: action, object: g.object}
		if wildcard && action != rbac.ActionRead && action != rbac.ActionUse {
			withheld = append(withheld, s)
			continue
		}
		out = append(out, addition{grant: s, why: why})
	}
	return out, withheld
}

// convertRBAC converts the RBAC ConfigMap: its keys are copied, and its
// policy translated and validated as v2 validates it.
func convertRBAC(ctx context.Context, in Input, res *Result) (*corev1.ConfigMap, error) {
	object := "ConfigMap " + in.Namespace + "/" + names.V1(names.RBAC)
	policy, ok := in.RBAC.Data[PolicyKey]
	if !ok {
		return nil, fmt.Errorf("the %s has no key %s, which v1 requires", object, PolicyKey)
	}
	t, err := translatePolicy(policy, in.Providers)
	if err != nil {
		return nil, fmt.Errorf("v1 rejects the RBAC policy in the %s, so it enforces an earlier one or none: fix it in v1 first: %w", object, err)
	}
	cm := newConfigMap(in.Namespace, names.V2(names.RBAC))
	cm.Data = maps.Clone(in.RBAC.Data)
	cm.Data[PolicyKey] = t.text
	validation, err := validateV2(ctx, cm)
	if err != nil {
		return nil, fmt.Errorf("the translated RBAC policy fails v2's validation: %w", err)
	}

	note := func(l lineNote) Note {
		return Note{Object: object, Field: policyField, Message: fmt.Sprintf("line %d, %q: %s", l.line.n, strings.TrimSpace(l.line.text), l.message)}
	}
	for _, l := range t.dropped {
		res.Dropped = append(res.Dropped, note(l))
	}
	for _, l := range t.changed {
		res.Changed = append(res.Changed, note(l))
	}
	if t.starActions {
		res.Changed = append(res.Changed, Note{Object: object, Field: policyField, Message: fmt.Sprintf(
			"a '*' action became the actions it allowed in v1, one by one, and %s, which reads the lifecycle events of the objects the rule"+
				" covers and which v1 didn't have; v2's '*' would also allow every action v2 adds later", rbac.ActionReadEvents,
		)})
	}
	for _, d := range validation.Dropped {
		res.Dropped = append(res.Dropped, Note{Object: object, Field: policyField, Message: "v2 ignores the rule " + d.String()})
	}
	return cm, nil
}

// validateV2 validates the policy in cm with v2's validation, the one its
// server runs when it loads the policy and `everestctl settings rbac
// validate` runs, and returns what it found.
func validateV2(ctx context.Context, cm *corev1.ConfigMap) (rbac.Validation, error) {
	if cm.Namespace == "" {
		return rbac.Validation{}, errors.New("the RBAC ConfigMap has no namespace")
	}
	// v2 reads its policy from a ConfigMap of its own name.
	v2 := cm.DeepCopy()
	v2.Name = common.EverestRBACConfigMapName
	c := fake.NewClientBuilder().WithObjects(v2).Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), cm.Namespace).WithKubernetesClient(c)
	return rbac.ValidatePolicy(ctx, k, "")
}
