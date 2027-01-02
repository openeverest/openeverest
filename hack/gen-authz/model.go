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

package main

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// The model mirrors the types of internal/rbac/requirements.go, which the
// generator does not import: it must run when the file it writes there
// does not build.

const (
	kindOperation = "KindOperation"
	kindPseudo    = "KindPseudoOperation"
	kindRoute     = "KindRoute"

	accessPublic        = "AccessPublic"
	accessAuthenticated = "AccessAuthenticated"
	accessGranted       = "AccessGranted"

	fromPath   = "FromPath"
	fromBody   = "FromBody"
	fromStored = "FromStored"
	fromItem   = "FromItem"
	fromReview = "FromReview"
)

// The extensions http-api.yaml carries.
const (
	authzExt            = "x-openeverest-authz"
	pseudoOperationsExt = "x-openeverest-authz-pseudo-operations"
	routesExt           = "x-openeverest-authz-routes"
	resourceNameExt     = "x-openeverest-resource-name"
	additionalNamesExt  = "x-openeverest-additional-resource-names"
)

// actions are the RBAC actions a requirement may name: internal/rbac's, without
// "*", which only policies use.
//
//nolint:gochecknoglobals // a constant list
var actions = []string{"create", "read", "update", "delete", "use", "create-from-preset", "read-connection", "read-events"}

var (
	nameRE     = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)
	resourceRE = regexp.MustCompile(`^[a-z][a-z-]*$`)
	pathParam  = regexp.MustCompile(`\{([^}]+)\}`)
)

type segment struct {
	Param   string
	Literal string
}

type param struct {
	Name     string
	In       string
	From     []string
	Absent   string
	Required bool
}

type when struct {
	Set, Unset, AnySet, Differ []string
}

type requirement struct {
	Resource, Action string
	Object           []segment
	Field            string
	Reference        bool
	When             when
	EnforcedBy       string
}

type condition struct {
	Field, When      string
	Resource, Action string
	Object           []segment
	ImpliedBy        []string
	EnforcedBy       string
}

type alternative struct {
	Action   string
	Fallback bool
	When     when
	Requires []requirement
	Hooks    []string
}

type list struct {
	Items          []string
	Params         []param
	Requires       []requirement
	Hooks          []string
	UCAction       string
	UCResources    []string
	hasUnknownClus bool
}

type operation struct {
	ID, Kind         string
	Method, Path     string
	Access           string
	RefusesDelegated bool
	Resource, Action string
	Object           []segment
	ObjectResolver   string
	Params           []param
	Alternative      *alternative
	Requires         []requirement
	Conditional      []condition
	Hooks            []string
	List             *list
	PublicWhen       string
}

// table is what the generator emits.
type table struct {
	Operations       []operation
	PseudoOperations []operation
	Routes           []operation
	// Resources and PathResources are what gen-rbac-resources emitted.
	Resources     []string
	PathResources map[string]string
	SkipPaths     []string
}

// hooks returns every hook the table names, sorted.
func (t *table) hooks() []string {
	var names []string
	add := func(hs ...string) {
		for _, h := range hs {
			if h != "" && !slices.Contains(names, h) {
				names = append(names, h)
			}
		}
	}
	addRequirements := func(rs []requirement) {
		for _, r := range rs {
			add(r.EnforcedBy)
		}
	}
	for _, ops := range [][]operation{t.Operations, t.PseudoOperations, t.Routes} {
		for _, op := range ops {
			add(op.Hooks...)
			add(op.ObjectResolver, op.PublicWhen)
			addRequirements(op.Requires)
			for _, c := range op.Conditional {
				add(c.When, c.EnforcedBy)
			}
			if a := op.Alternative; a != nil {
				add(a.Hooks...)
				addRequirements(a.Requires)
			}
			if l := op.List; l != nil {
				add(l.Hooks...)
				addRequirements(l.Requires)
			}
		}
	}
	sort.Strings(names)
	return names
}

// load builds the table from the OpenAPI document at specFile.
func load(specFile string) (*table, error) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load OpenAPI spec: %w", err)
	}
	return build(doc)
}

func build(doc *openapi3.T) (*table, error) {
	t := &table{PathResources: make(map[string]string)}
	resources := make(map[string]bool)
	errs := slices.Concat(
		buildPaths(doc, t, resources),
		buildPseudoOperations(doc, t),
		buildRoutes(doc, t),
	)
	errs = append(errs, checkIDsAndResources(t, resources)...)
	if len(errs) > 0 {
		sort.Slice(errs, func(i, j int) bool { return errs[i].Error() < errs[j].Error() })
		return nil, errors.Join(errs...)
	}

	for r := range resources {
		t.Resources = append(t.Resources, r)
	}
	sort.Strings(t.Resources)
	sort.Strings(t.SkipPaths)
	byID := func(ops []operation) {
		sort.Slice(ops, func(i, j int) bool { return ops[i].ID < ops[j].ID })
	}
	byID(t.Operations)
	byID(t.PseudoOperations)
	sort.SliceStable(t.Routes, func(i, j int) bool { return t.Routes[i].Path < t.Routes[j].Path })
	return t, nil
}

// buildPaths builds the table's operations from the document's paths, and
// records each path's resource in resources.
func buildPaths(doc *openapi3.T, t *table, resources map[string]bool) []error {
	var errs []error
	for path, item := range doc.Paths.Map() {
		echoPath := strings.NewReplacer("{", ":", "}", "").Replace(path)
		pathResource := ""
		if v, ok := item.Extensions[resourceNameExt].(string); ok && v != "" {
			pathResource = v
			resources[v] = true
			t.PathResources[echoPath] = v
		} else {
			t.SkipPaths = append(t.SkipPaths, echoPath)
		}
		if names, ok := item.Extensions[additionalNamesExt].([]any); ok {
			for _, name := range names {
				if s, ok := name.(string); ok && s != "" {
					resources[s] = true
				}
			}
		}
		for method, op := range item.Operations() {
			built, err := buildOperation(doc, path, pathResource, method, op)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s %s (%s): %w", method, path, op.OperationID, err))
				continue
			}
			t.Operations = append(t.Operations, built)
		}
	}
	return errs
}

// buildPseudoOperations builds the table's pseudo-operations from the
// document's top-level extension.
func buildPseudoOperations(doc *openapi3.T, t *table) []error {
	raw, ok := doc.Extensions[pseudoOperationsExt]
	if !ok {
		return []error{fmt.Errorf("the document has no %s", pseudoOperationsExt)}
	}
	var specs map[string]authzSpec
	if err := decodeStrict(raw, &specs); err != nil {
		return []error{fmt.Errorf("%s: %w", pseudoOperationsExt, err)}
	}
	var errs []error
	for id, spec := range specs {
		built, err := buildEntry(id, kindPseudo, "", "", "", nil, spec)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", pseudoOperationsExt, id, err))
			continue
		}
		t.PseudoOperations = append(t.PseudoOperations, built)
	}
	return errs
}

// buildRoutes builds the table's routes outside OpenAPI from the
// document's top-level extension.
func buildRoutes(doc *openapi3.T, t *table) []error {
	raw, ok := doc.Extensions[routesExt]
	if !ok {
		return []error{fmt.Errorf("the document has no %s", routesExt)}
	}
	var specs []authzSpec
	if err := decodeStrict(raw, &specs); err != nil {
		return []error{fmt.Errorf("%s: %w", routesExt, err)}
	}
	var errs []error
	for _, spec := range specs {
		built, err := buildRoute(spec)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s %s: %w", routesExt, spec.Method, spec.Path, err))
			continue
		}
		t.Routes = append(t.Routes, built)
	}
	return errs
}

// checkIDsAndResources checks no entry is declared twice and every grant
// names a resource some path declares.
func checkIDsAndResources(t *table, resources map[string]bool) []error {
	var errs []error
	ids := make(map[string]bool)
	for _, ops := range [][]operation{t.Operations, t.PseudoOperations, t.Routes} {
		for _, op := range ops {
			if ids[op.ID] {
				errs = append(errs, fmt.Errorf("%s is declared twice", op.ID))
			}
			ids[op.ID] = true
			for _, r := range grantResources(op) {
				if !resources[r] {
					errs = append(errs, fmt.Errorf("%s: resource %q is not the x-openeverest-resource-name of any path", op.ID, r))
				}
			}
		}
	}
	return errs
}

// grantResources returns the resources an entry names in its grants.
func grantResources(op operation) []string {
	var rs []string
	if op.Resource != "" && !strings.HasPrefix(op.Resource, "{") {
		rs = append(rs, op.Resource)
	}
	for _, r := range op.Requires {
		rs = append(rs, r.Resource)
	}
	for _, c := range op.Conditional {
		rs = append(rs, c.Resource)
	}
	if op.Alternative != nil {
		for _, r := range op.Alternative.Requires {
			rs = append(rs, r.Resource)
		}
	}
	if op.List != nil {
		for _, r := range op.List.Requires {
			rs = append(rs, r.Resource)
		}
		rs = append(rs, op.List.UCResources...)
	}
	return rs
}

func buildOperation(doc *openapi3.T, path, pathResource, method string, op *openapi3.Operation) (operation, error) {
	if op.OperationID == "" {
		return operation{}, errors.New("no operationId")
	}
	raw, ok := op.Extensions[authzExt]
	if !ok {
		return operation{}, fmt.Errorf("no %s: every operation must say what it needs", authzExt)
	}
	var spec authzSpec
	if err := decodeStrict(raw, &spec); err != nil {
		return operation{}, fmt.Errorf("%s: %w", authzExt, err)
	}
	if spec.Name != "" || spec.Method != "" || spec.Path != "" {
		return operation{}, errors.New("name, method and path are for routes only")
	}

	if err := checkPublic(doc, op, spec); err != nil {
		return operation{}, err
	}
	if spec.Resource == "" {
		spec.Resource = pathResource
	}
	if spec.Action == "" {
		spec.Action = defaultAction(method)
	}
	built, err := buildEntry(op.OperationID, kindOperation, method, path, defaultIn(method), pathParams(path), spec)
	if err != nil {
		return operation{}, err
	}
	locatePathParams(&built)
	if method == http.MethodPost && built.Access == accessGranted {
		if p, ok := findParam(built.Params, "name"); !ok || p.In != fromBody {
			return operation{}, errors.New("a create must declare name, the new object's name in the body")
		}
	}
	return built, nil
}

// checkPublic checks an operation is public exactly when its security
// requires no authentication.
func checkPublic(doc *openapi3.T, op *openapi3.Operation, spec authzSpec) error {
	security := doc.Security
	if op.Security != nil {
		security = *op.Security
	}
	unauthenticated := len(security) == 0
	if spec.Public != unauthenticated {
		return fmt.Errorf("public is %t but the operation's security requires authentication: %t", spec.Public, !unauthenticated)
	}
	return nil
}

func buildRoute(spec authzSpec) (operation, error) {
	switch {
	case spec.Name == "" || !nameRE.MatchString(spec.Name):
		return operation{}, fmt.Errorf("a route needs a name matching %s", nameRE)
	case spec.Method == "":
		return operation{}, errors.New("a route needs a method, * for every method")
	case !strings.HasPrefix(spec.Path, "/"):
		return operation{}, errors.New("a route needs its full path")
	}
	in := fromPath
	built, err := buildEntry(spec.Name, kindRoute, spec.Method, spec.Path, in, pathParams(spec.Path), spec)
	if err != nil {
		return operation{}, err
	}
	return built, nil
}

// buildEntry builds an operation, a pseudo-operation or a route from its
// spec. declaredIn is where its declared params come from; params are its
// path params.
func buildEntry(id, kind, method, path, declaredIn string, params []param, spec authzSpec) (operation, error) {
	if !nameRE.MatchString(id) {
		return operation{}, fmt.Errorf("id %q must match %s", id, nameRE)
	}
	op := operation{ID: id, Kind: kind, Method: method, Path: path, Params: params}
	if kind == kindPseudo {
		declaredIn = fromReview
	}
	for _, p := range spec.Params {
		if _, dup := findParam(op.Params, p.Name); dup {
			return operation{}, fmt.Errorf("param %s is declared twice", p.Name)
		}
		built, err := buildParam(p, declaredIn)
		if err != nil {
			return operation{}, err
		}
		op.Params = append(op.Params, built)
	}

	if err := buildAccess(&op, spec); err != nil {
		return operation{}, err
	}
	op.ObjectResolver = spec.ObjectResolver
	op.PublicWhen = spec.PublicWhen
	if op.PublicWhen != "" && kind != kindRoute {
		return operation{}, errors.New("publicWhen is for routes only")
	}

	if err := buildChecks(&op, spec, path); err != nil {
		return operation{}, err
	}
	for _, h := range []string{op.ObjectResolver, op.PublicWhen} {
		if h != "" && !nameRE.MatchString(h) {
			return operation{}, fmt.Errorf("hook %q must match %s", h, nameRE)
		}
	}
	return op, nil
}

// buildAccess sets op's access, and its resource and action when it needs
// a grant.
func buildAccess(op *operation, spec authzSpec) error {
	if d := spec.Delegated; d != nil {
		switch {
		case *d:
			return errors.New("delegated: true is the default; leave it out")
		case spec.Public:
			return errors.New("a public operation takes no token to refuse")
		}
		op.RefusesDelegated = true
	}
	switch {
	case spec.Public && spec.Authenticated:
		return errors.New("public and authenticated are exclusive")
	case spec.Public:
		op.Access = accessPublic
		return checkNoGrant(spec)
	case spec.Authenticated:
		op.Access = accessAuthenticated
		return checkNoGrant(spec)
	}
	op.Access = accessGranted
	switch {
	case spec.Resource == "":
		return errors.New("no resource: the path has no x-openeverest-resource-name")
	case spec.Object == "" && spec.ObjectResolver == "":
		return errors.New("no object")
	case spec.Object != "" && spec.ObjectResolver != "":
		return errors.New("object and objectResolver are exclusive")
	}
	op.Resource, op.Action = spec.Resource, spec.Action
	if err := checkResource(op.Resource, op.Kind == kindPseudo); err != nil {
		return err
	}
	return checkAction(op.Action)
}

// checkNoGrant checks an operation that needs no grant declares nothing a
// grant would need. Its resource and action, defaulted from the path, are
// left out of the table.
func checkNoGrant(spec authzSpec) error {
	if spec.Object != "" || spec.Alternative != nil || len(spec.Requires) > 0 || len(spec.Conditional) > 0 || len(spec.Hooks) > 0 {
		return errors.New("an operation that needs no grant has no object, requirements or hooks")
	}
	return nil
}

// buildChecks sets op's object, requirements, conditions, hooks,
// alternative and list filter.
func buildChecks(op *operation, spec authzSpec, path string) error {
	known := op.Params
	if spec.List != nil {
		l, err := buildList(*spec.List, *op, path)
		if err != nil {
			return fmt.Errorf("list: %w", err)
		}
		op.List = l
		known = mergeParams(op.Params, l.Params)
	}

	var err error
	if spec.Object != "" {
		if op.Object, err = parseTemplate(spec.Object, known); err != nil {
			return fmt.Errorf("object: %w", err)
		}
	}
	if op.Requires, err = buildRequirements(spec.Requires, known); err != nil {
		return err
	}
	for _, c := range spec.Conditional {
		built, err := buildCondition(c, known)
		if err != nil {
			return err
		}
		op.Conditional = append(op.Conditional, built)
	}
	if op.Hooks, err = checkHooks(spec.Hooks); err != nil {
		return err
	}
	if a := spec.Alternative; a != nil {
		if op.Access != accessGranted {
			return errors.New("an alternative needs an own grant to stand in for")
		}
		if op.Alternative, err = buildAlternative(*a, known); err != nil {
			return fmt.Errorf("alternative: %w", err)
		}
	}
	return nil
}

func buildAlternative(a alternativeSpec, known []param) (*alternative, error) {
	if err := checkAction(a.Action); err != nil {
		return nil, err
	}
	alt := &alternative{Action: a.Action, Fallback: a.Fallback}
	var err error
	if alt.When, err = buildWhen(a.When, known); err != nil {
		return nil, err
	}
	if alt.Requires, err = buildRequirements(a.Requires, known); err != nil {
		return nil, err
	}
	if alt.Hooks, err = checkHooks(a.Hooks); err != nil {
		return nil, err
	}
	return alt, nil
}

func buildList(spec listSpec, op operation, path string) (*list, error) {
	l := &list{Items: []string{"items"}}
	if spec.Items != nil {
		items, err := parsePath(*spec.Items)
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		l.Items = items
	}
	for _, p := range spec.Params {
		built, err := buildParam(p, fromItem)
		if err != nil {
			return nil, err
		}
		if built.From == nil {
			return nil, fmt.Errorf("item param %s has no from", p.Name)
		}
		l.Params = append(l.Params, built)
	}
	known := mergeParams(op.Params, l.Params)
	var err error
	if l.Requires, err = buildRequirements(spec.Requires, known); err != nil {
		return nil, err
	}
	if l.Hooks, err = checkHooks(spec.Hooks); err != nil {
		return nil, err
	}
	if !strings.Contains(path, "{cluster}") {
		if spec.UnknownCluster != nil {
			return nil, errors.New("unknownCluster on a path without a cluster")
		}
		return l, nil
	}
	uc := spec.UnknownCluster
	if uc == nil {
		if op.Access != accessGranted {
			return nil, errors.New("a list that needs no grant must say which grants show an unknown cluster")
		}
		uc = &unknownClusterSpec{Action: op.Action, Resources: []string{op.Resource}}
	}
	if err := checkUnknownCluster(*uc); err != nil {
		return nil, fmt.Errorf("unknownCluster: %w", err)
	}
	l.UCAction, l.UCResources, l.hasUnknownClus = uc.Action, uc.Resources, true
	return l, nil
}

func checkUnknownCluster(uc unknownClusterSpec) error {
	if err := checkAction(uc.Action); err != nil {
		return err
	}
	if len(uc.Resources) == 0 {
		return errors.New("no resources")
	}
	for _, r := range uc.Resources {
		if err := checkResource(r, false); err != nil {
			return err
		}
	}
	return nil
}

func buildParam(p namedParam, in string) (param, error) {
	if !nameRE.MatchString(p.Name) {
		return param{}, fmt.Errorf("param %q must match %s", p.Name, nameRE)
	}
	built := param{Name: p.Name, In: in, Absent: p.Absent, Required: p.Required}
	if p.From != "" {
		from, err := parsePath(p.From)
		if err != nil {
			return param{}, fmt.Errorf("param %s: %w", p.Name, err)
		}
		built.From = from
	} else if in == fromBody || in == fromStored {
		return param{}, fmt.Errorf("param %s: no from: where is it in the object?", p.Name)
	}
	if built.Absent != "" && built.Absent != "*" {
		return param{}, fmt.Errorf("param %s: absent may only be *", p.Name)
	}
	if built.Absent != "" && built.Required {
		return param{}, fmt.Errorf("param %s: absent and required are exclusive", p.Name)
	}
	return built, nil
}

func buildRequirements(specs []requirementSpec, known []param) ([]requirement, error) {
	var rs []requirement
	for _, s := range specs {
		resource, action, object, err := parseGrant(s.Grant, known)
		if err != nil {
			return nil, err
		}
		r := requirement{
			Resource: resource, Action: action, Object: object,
			Field: s.Field, Reference: s.Reference, EnforcedBy: s.EnforcedBy,
		}
		if r.When, err = buildWhen(s.When, known); err != nil {
			return nil, fmt.Errorf("grant %s: %w", s.Grant, err)
		}
		if r.EnforcedBy != "" && !nameRE.MatchString(r.EnforcedBy) {
			return nil, fmt.Errorf("grant %s: hook %q must match %s", s.Grant, r.EnforcedBy, nameRE)
		}
		if r.Reference && r.Field == "" {
			return nil, fmt.Errorf("grant %s: a reference names its field", s.Grant)
		}
		rs = append(rs, r)
	}
	return rs, nil
}

func buildCondition(s conditionSpec, known []param) (condition, error) {
	resource, action, object, err := parseGrant(s.Grant, known)
	if err != nil {
		return condition{}, err
	}
	switch {
	case s.Field == "":
		return condition{}, fmt.Errorf("condition %s: no field", s.Grant)
	case !nameRE.MatchString(s.When):
		return condition{}, fmt.Errorf("condition %s: when must name a hook matching %s", s.Grant, nameRE)
	case !nameRE.MatchString(s.EnforcedBy):
		return condition{}, fmt.Errorf("condition %s: enforcedBy must name a hook matching %s", s.Grant, nameRE)
	}
	for _, p := range s.ImpliedBy {
		if _, ok := findParam(known, p); !ok {
			return condition{}, fmt.Errorf("condition %s: impliedBy names unknown param %s", s.Grant, p)
		}
	}
	return condition{
		Field: s.Field, When: s.When, Resource: resource, Action: action, Object: object,
		ImpliedBy: s.ImpliedBy, EnforcedBy: s.EnforcedBy,
	}, nil
}

func buildWhen(s whenSpec, known []param) (when, error) {
	for _, names := range [][]string{s.Set, s.Unset, s.AnySet, s.Differ} {
		for _, n := range names {
			if _, ok := findParam(known, n); !ok {
				return when{}, fmt.Errorf("when names unknown param %s", n)
			}
		}
	}
	if len(s.Differ) > 0 && len(s.Differ) != 2 {
		return when{}, errors.New("differ names two params")
	}
	return when(s), nil
}

func checkHooks(hooks []string) ([]string, error) {
	for _, h := range hooks {
		if !nameRE.MatchString(h) {
			return nil, fmt.Errorf("hook %q must match %s", h, nameRE)
		}
	}
	return hooks, nil
}

func checkAction(action string) error {
	if !slices.Contains(actions, action) {
		return fmt.Errorf("unknown action %q", action)
	}
	return nil
}

func checkResource(resource string, mayBeParam bool) error {
	if mayBeParam && pathParam.MatchString(resource) {
		return nil
	}
	if !resourceRE.MatchString(resource) {
		return fmt.Errorf("resource %q is not a resource name", resource)
	}
	return nil
}

// parseGrant parses resource:action:object.
func parseGrant(grant string, known []param) (string, string, []segment, error) {
	parts := strings.SplitN(grant, ":", 3) //nolint:mnd // resource, action, object
	if len(parts) != 3 {                   //nolint:mnd
		return "", "", nil, fmt.Errorf("grant %q is not resource:action:object", grant)
	}
	if err := checkResource(parts[0], false); err != nil {
		return "", "", nil, fmt.Errorf("grant %s: %w", grant, err)
	}
	if err := checkAction(parts[1]); err != nil {
		return "", "", nil, fmt.Errorf("grant %s: %w", grant, err)
	}
	object, err := parseTemplate(parts[2], known)
	if err != nil {
		return "", "", nil, fmt.Errorf("grant %s: %w", grant, err)
	}
	return parts[0], parts[1], object, nil
}

// parseTemplate parses an object template such as
// {cluster}/{namespace}/{instance}: every segment is a known param or the
// literal *.
func parseTemplate(template string, known []param) ([]segment, error) {
	var segments []segment
	for part := range strings.SplitSeq(template, "/") {
		switch {
		case strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}"):
			name := part[1 : len(part)-1]
			if _, ok := findParam(known, name); !ok {
				return nil, fmt.Errorf("%s names unknown param %s", template, name)
			}
			segments = append(segments, segment{Param: name})
		case part == "*":
			segments = append(segments, segment{Literal: part})
		default:
			return nil, fmt.Errorf("%s: segment %q is neither a {param} nor *", template, part)
		}
	}
	return segments, nil
}

// parsePath parses the path of a field, such as spec.storageRef.name or
// metadata.annotations[openeverest.io/instance-preset]; "." is the object
// itself.
func parsePath(path string) ([]string, error) {
	if path == "." {
		return []string{}, nil
	}
	var parts []string
	for path != "" {
		if strings.HasPrefix(path, "[") {
			end := strings.Index(path, "]")
			if end < 0 {
				return nil, fmt.Errorf("unclosed [ in %s", path)
			}
			parts = append(parts, path[1:end])
			path = strings.TrimPrefix(path[end+1:], ".")
			continue
		}
		end := strings.IndexAny(path, ".[")
		if end < 0 {
			end = len(path)
		}
		if end == 0 {
			return nil, fmt.Errorf("empty field in %s", path)
		}
		parts = append(parts, path[:end])
		path = strings.TrimPrefix(path[end:], ".")
	}
	if len(parts) == 0 {
		return nil, errors.New("empty path")
	}
	return parts, nil
}

// pathParams returns the params of a path, in order.
func pathParams(path string) []param {
	matches := pathParam.FindAllStringSubmatch(path, -1)
	params := make([]param, 0, len(matches))
	for _, m := range matches {
		params = append(params, param{Name: m[1], In: fromPath})
	}
	return params
}

// locatePathParams sets where the path params of an operation on one
// object are found in it: the namespace and the object's own name, the last
// path param, in its metadata. Clusters are not Kubernetes objects, and a
// list acts on no one object.
func locatePathParams(op *operation) {
	if op.List != nil || op.Resource == "clusters" || op.Access != accessGranted {
		return
	}
	last := len(op.Params) - 1
	for last >= 0 && op.Params[last].In != fromPath {
		last--
	}
	for i := range op.Params {
		p := &op.Params[i]
		switch {
		case p.In != fromPath || p.Name == "cluster":
		case p.Name == "namespace":
			p.From = []string{"metadata", "namespace"}
		case i == last:
			p.From = []string{"metadata", "name"}
		}
	}
}

func findParam(params []param, name string) (param, bool) {
	for _, p := range params {
		if p.Name == name {
			return p, true
		}
	}
	return param{}, false
}

// mergeParams returns params with item params replacing those of the same
// name.
func mergeParams(params, items []param) []param {
	merged := make([]param, 0, len(params)+len(items))
	for _, p := range params {
		if _, shadowed := findParam(items, p.Name); !shadowed {
			merged = append(merged, p)
		}
	}
	return append(merged, items...)
}

func defaultAction(method string) string {
	switch method {
	case http.MethodPost:
		return "create"
	case http.MethodPut, http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	default:
		return "read"
	}
}

func defaultIn(method string) string {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return fromBody
	default:
		return fromStored
	}
}
