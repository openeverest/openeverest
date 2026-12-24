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
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/chart"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func crdGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: kindCRD}
}

// chartCRDs returns the CRDs the locked extension charts bundle, in their
// crds directories and their subcharts': the Percona operators' CRDs.
func chartCRDs(sc *steps.Context) ([]*unstructured.Unstructured, error) {
	if sc.Lock == nil {
		return nil, nil
	}
	var out []*unstructured.Unstructured
	seen := make(map[string]bool)
	for _, c := range sc.Lock.Extensions {
		ch, err := loadChart(sc, c)
		if err != nil {
			return nil, err
		}
		for _, crd := range ch.CRDObjects() {
			objs, err := helmx.DecodeManifest(string(crd.File.Data))
			if err != nil {
				return nil, fmt.Errorf("read %s of chart %s %s: %w", crd.Filename, c.Chart, c.Version, err)
			}
			for _, u := range objs {
				if u.GroupVersionKind() != crdGVK() || seen[u.GetName()] {
					continue
				}
				seen[u.GetName()] = true
				out = append(out, u)
			}
		}
	}
	return out, nil
}

// applyCRDs applies the CRDs of the providers' operators before any
// operator of theirs starts: Helm installs a chart's CRDs only when they
// don't exist, and OLM installed v1's, of the operator version v1 ran. A
// newer operator over its predecessor's CRDs would have the fields it
// added pruned from every write.
func (s *switcher) applyCRDs(ctx context.Context, sc *steps.Context) error {
	crds, err := chartCRDs(sc)
	if err != nil {
		return err
	}
	for _, crd := range crds {
		if err := sc.Client.Apply(ctx, client.ApplyConfigurationFromUnstructured(crd.DeepCopy()),
			client.FieldOwner(FieldManager), client.ForceOwnership,
		); err != nil {
			return fmt.Errorf("apply the CRD %s: %w", crd.GetName(), err)
		}
		sc.Out.Actionf("apply the CRD %s", crd.GetName())
	}
	return s.wait(ctx, sc, "the CRDs to be established", time.Minute, func(ctx context.Context) (bool, string, error) {
		var pending []string
		for _, crd := range crds {
			live := &apiextensionsv1.CustomResourceDefinition{}
			if err := getTyped(ctx, sc.Client, crd.GetName(), live); err != nil {
				return false, "", err
			}
			if !established(live) {
				pending = append(pending, crd.GetName())
			}
		}
		return len(pending) == 0, "not yet: " + strings.Join(pending, ", "), nil
	})
}

// verifyCRDs checks that the schema of each version of each CRD is the
// chart's.
func (s *switcher) verifyCRDs(ctx context.Context, sc *steps.Context) error {
	crds, err := chartCRDs(sc)
	if err != nil {
		return err
	}
	for _, crd := range crds {
		want := &apiextensionsv1.CustomResourceDefinition{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(crd.Object, want); err != nil {
			return fmt.Errorf("read the CRD %s of the chart: %w", crd.GetName(), err)
		}
		live := &apiextensionsv1.CustomResourceDefinition{}
		if err := getTyped(ctx, sc.Client, crd.GetName(), live); err != nil {
			return err
		}
		if diff := schemaDiff(want, live); diff != "" {
			return fmt.Errorf("the CRD %s isn't the chart's: %s", crd.GetName(), diff)
		}
	}
	return nil
}

// schemaDiff says how the versions or schemas of live differ from want's,
// "" when they don't.
func schemaDiff(want, live *apiextensionsv1.CustomResourceDefinition) string {
	served := make(map[string]apiextensionsv1.CustomResourceDefinitionVersion, len(live.Spec.Versions))
	for _, v := range live.Spec.Versions {
		served[v.Name] = v
	}
	for _, v := range want.Spec.Versions {
		got, ok := served[v.Name]
		if !ok {
			return "version " + v.Name + " is missing"
		}
		if !equality.Semantic.DeepEqual(v.Schema, got.Schema) {
			return "the schema of version " + v.Name + " differs"
		}
	}
	return ""
}

// getTyped reads the CRD name into crd, through an unstructured object:
// the client's scheme doesn't know CRDs.
func getTyped(ctx context.Context, c client.Reader, name string, crd *apiextensionsv1.CustomResourceDefinition) error {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(crdGVK())
	if err := c.Get(ctx, client.ObjectKey{Name: name}, u); err != nil {
		return fmt.Errorf("read the CRD %s: %w", name, err)
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, crd); err != nil {
		return fmt.Errorf("read the CRD %s: %w", name, err)
	}
	return nil
}

func established(crd *apiextensionsv1.CustomResourceDefinition) bool {
	for _, c := range crd.Status.Conditions {
		if c.Type == apiextensionsv1.Established {
			return c.Status == apiextensionsv1.ConditionTrue
		}
	}
	return false
}

// loadChart loads the archive of c from the work directory, after checking
// its digest against the lockfile: switch fetches no chart.
func loadChart(sc *steps.Context, c planfile.ChartLock) (*chart.Chart, error) {
	ch, err := helmx.LoadArchive(c.Path(sc.Workdir), c.ArchiveSHA256)
	if err != nil {
		return nil, fmt.Errorf("chart %s %s: %w", c.Chart, c.Version, err)
	}
	return ch, nil
}
