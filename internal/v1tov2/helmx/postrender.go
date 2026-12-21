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

package helmx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"helm.sh/helm/v3/pkg/postrender"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// Match selects rendered objects by kind and name, and by namespace
// unless Namespace is "". An object rendered without a namespace, which
// Helm puts in the release namespace, matches any Namespace.
type Match struct {
	Kind      string
	Namespace string
	Name      string
}

func (m Match) String() string {
	if m.Namespace == "" {
		return m.Kind + " " + m.Name
	}
	return m.Kind + " " + m.Namespace + "/" + m.Name
}

func (m Match) matches(u *unstructured.Unstructured) bool {
	if u.GetKind() != m.Kind || u.GetName() != m.Name {
		return false
	}
	return m.Namespace == "" || u.GetNamespace() == "" || u.GetNamespace() == m.Namespace
}

// MatchOf returns the Match of u.
func MatchOf(u *unstructured.Unstructured) Match {
	return Match{Kind: u.GetKind(), Namespace: u.GetNamespace(), Name: u.GetName()}
}

// objectsFunc is a post-renderer that edits the rendered objects.
type objectsFunc func([]*unstructured.Unstructured) ([]*unstructured.Unstructured, error)

func (f objectsFunc) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	objs, err := decode(rendered)
	if err != nil {
		return nil, err
	}
	if objs, err = f(objs); err != nil {
		return nil, err
	}
	return encode(objs)
}

// Drop returns a post-renderer that leaves out the objects matching any
// of matches, e.g. the platform objects switch creates before installing
// the core chart.
func Drop(matches ...Match) postrender.PostRenderer { //nolint:ireturn // Helm's interface.
	return objectsFunc(func(objs []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
		kept := objs[:0]
		for _, u := range objs {
			drop := false
			for _, m := range matches {
				if m.matches(u) {
					drop = true
					break
				}
			}
			if !drop {
				kept = append(kept, u)
			}
		}
		return kept, nil
	})
}

// Replace returns a post-renderer that replaces each rendered object
// matching one of objs with it, stripped of its server-set metadata and
// status, e.g. to have Helm write v1's exact platform objects back. It
// fails when one of objs matches no rendered object.
func Replace(objs ...*unstructured.Unstructured) postrender.PostRenderer { //nolint:ireturn // Helm's interface.
	return objectsFunc(func(rendered []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
		for _, repl := range objs {
			m := MatchOf(repl)
			found := false
			for i, u := range rendered {
				if m.matches(u) {
					rendered[i] = clean(repl)
					found = true
				}
			}
			if !found {
				return nil, fmt.Errorf("replace %s: the chart renders no such object", m)
			}
		}
		return rendered, nil
	})
}

// clean returns a copy of u without what the API server sets.
func clean(u *unstructured.Unstructured) *unstructured.Unstructured {
	c := u.DeepCopy()
	for _, f := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink"} {
		unstructured.RemoveNestedField(c.Object, "metadata", f)
	}
	unstructured.RemoveNestedField(c.Object, "status")
	return c
}

// SetSubscriptionStartingCSV returns a post-renderer that sets
// spec.startingCSV of the rendered OLM Subscriptions to csvs[namespace/
// name], and keeps their install plans on manual approval, so that OLM
// installs the operator version v1 ran rather than the channel's latest.
// A Subscription rendered without a namespace is looked up by name alone.
func SetSubscriptionStartingCSV(csvs map[string]string) postrender.PostRenderer { //nolint:ireturn // Helm's interface.
	return objectsFunc(func(objs []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
		for _, u := range objs {
			if u.GetKind() != "Subscription" || u.GroupVersionKind().Group != "operators.coreos.com" {
				continue
			}
			csv, ok := csvs[u.GetNamespace()+"/"+u.GetName()]
			if !ok && u.GetNamespace() == "" {
				for key, v := range csvs {
					if _, name, _ := cutLast(key); name == u.GetName() {
						csv, ok = v, true
					}
				}
			}
			if !ok {
				continue
			}
			if err := unstructured.SetNestedField(u.Object, csv, "spec", "startingCSV"); err != nil {
				return nil, fmt.Errorf("set the startingCSV of Subscription %s: %w", u.GetName(), err)
			}
			if err := unstructured.SetNestedField(u.Object, "Manual", "spec", "installPlanApproval"); err != nil {
				return nil, fmt.Errorf("set the installPlanApproval of Subscription %s: %w", u.GetName(), err)
			}
		}
		return objs, nil
	})
}

func cutLast(key string) (string, string, bool) {
	for i := len(key) - 1; i >= 0; i-- {
		if key[i] == '/' {
			return key[:i], key[i+1:], true
		}
	}
	return "", key, false
}

// Chain returns a post-renderer that runs each of prs in turn, skipping
// nil ones, or nil when there is none.
func Chain(prs ...postrender.PostRenderer) postrender.PostRenderer { //nolint:ireturn // Helm's interface.
	var nonNil []postrender.PostRenderer
	for _, pr := range prs {
		if pr != nil {
			nonNil = append(nonNil, pr)
		}
	}
	if len(nonNil) == 0 {
		return nil
	}
	return chain(nonNil)
}

type chain []postrender.PostRenderer

func (c chain) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	var err error
	for _, pr := range c {
		if rendered, err = pr.Run(rendered); err != nil {
			return nil, err
		}
	}
	return rendered, nil
}

// DecodeManifest splits a multi-document YAML manifest, such as a release's,
// into objects.
func DecodeManifest(manifest string) ([]*unstructured.Unstructured, error) {
	return decode(bytes.NewBufferString(manifest))
}

func decode(r io.Reader) ([]*unstructured.Unstructured, error) {
	dec := utilyaml.NewYAMLOrJSONDecoder(r, 4096)
	var objs []*unstructured.Unstructured
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, fmt.Errorf("decode the rendered manifests: %w", err)
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "{}" {
			continue
		}
		// Unstructured keeps integers as int64, where a map[string]any
		// would make them float64.
		u := &unstructured.Unstructured{}
		if err := u.UnmarshalJSON(raw); err != nil {
			return nil, fmt.Errorf("decode the rendered manifests: %w", err)
		}
		objs = append(objs, u)
	}
}

func encode(objs []*unstructured.Unstructured) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	for _, u := range objs {
		b, err := yaml.Marshal(u.Object)
		if err != nil {
			return nil, fmt.Errorf("encode %s %s: %w", u.GetKind(), u.GetName(), err)
		}
		buf.WriteString("---\n")
		buf.Write(b)
	}
	return &buf, nil
}
