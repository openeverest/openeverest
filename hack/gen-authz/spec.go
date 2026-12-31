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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// The x-openeverest-authz extension as http-api.yaml writes it. See
// internal/rbac/requirements.go for what each part means.

// authzSpec is an x-openeverest-authz extension: an operation's, a
// pseudo-operation's or a route's.
type authzSpec struct {
	Public         bool              `json:"public"`
	Authenticated  bool              `json:"authenticated"`
	Delegated      *bool             `json:"delegated"`
	Resource       string            `json:"resource"`
	Action         string            `json:"action"`
	Object         string            `json:"object"`
	ObjectResolver string            `json:"objectResolver"`
	Params         paramSpecs        `json:"params"`
	Alternative    *alternativeSpec  `json:"alternative"`
	Requires       []requirementSpec `json:"requires"`
	Conditional    []conditionSpec   `json:"conditional"`
	Hooks          []string          `json:"hooks"`
	List           *listSpec         `json:"list"`
	PublicWhen     string            `json:"publicWhen"`

	// Only for x-openeverest-authz-routes entries.
	Name   string `json:"name"`
	Method string `json:"method"`
	Path   string `json:"path"`
	// Description says what a pseudo-operation or a route is; it is not
	// generated.
	Description string `json:"description"`
}

// paramSpec is a declared param: the path of the field holding it, or an
// object with more.
type paramSpec struct {
	From     string `json:"from"`
	Absent   string `json:"absent"`
	Required bool   `json:"required"`
}

func (p *paramSpec) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return nil
	}
	var from string
	if err := json.Unmarshal(data, &from); err == nil {
		p.From = from
		return nil
	}
	type plain paramSpec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode((*plain)(p))
}

// namedParam is a paramSpec with its name.
type namedParam struct {
	paramSpec

	Name string
}

// paramSpecs are the declared params, sorted by name: a map, or a list of
// names for params no object holds.
type paramSpecs []namedParam

func (ps *paramSpecs) UnmarshalJSON(data []byte) error {
	var names []string
	if err := json.Unmarshal(data, &names); err == nil {
		for _, name := range names {
			*ps = append(*ps, namedParam{Name: name})
		}
		return nil
	}
	var byName map[string]paramSpec
	if err := json.Unmarshal(data, &byName); err != nil {
		return fmt.Errorf("params must be a map or a list of names: %w", err)
	}
	for name, spec := range byName {
		*ps = append(*ps, namedParam{Name: name, paramSpec: spec})
	}
	sort.Slice(*ps, func(i, j int) bool { return (*ps)[i].Name < (*ps)[j].Name })
	return nil
}

type whenSpec struct {
	Set    []string `json:"set"`
	Unset  []string `json:"unset"`
	AnySet []string `json:"anySet"`
	Differ []string `json:"differ"`
}

type requirementSpec struct {
	Grant      string   `json:"grant"`
	Field      string   `json:"field"`
	Reference  bool     `json:"reference"`
	When       whenSpec `json:"when"`
	EnforcedBy string   `json:"enforcedBy"`
}

type conditionSpec struct {
	Field      string   `json:"field"`
	When       string   `json:"when"`
	Grant      string   `json:"grant"`
	ImpliedBy  []string `json:"impliedBy"`
	EnforcedBy string   `json:"enforcedBy"`
}

type alternativeSpec struct {
	Action   string            `json:"action"`
	Fallback bool              `json:"fallback"`
	When     whenSpec          `json:"when"`
	Requires []requirementSpec `json:"requires"`
	Hooks    []string          `json:"hooks"`
}

type unknownClusterSpec struct {
	Action    string   `json:"action"`
	Resources []string `json:"resources"`
}

type listSpec struct {
	Items          *string             `json:"items"`
	Params         paramSpecs          `json:"params"`
	Requires       []requirementSpec   `json:"requires"`
	Hooks          []string            `json:"hooks"`
	UnknownCluster *unknownClusterSpec `json:"unknownCluster"`
}

// decodeStrict decodes an extension value, which the OpenAPI loader holds
// as decoded JSON, refusing fields the schema does not have.
func decodeStrict(value any, into any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}
