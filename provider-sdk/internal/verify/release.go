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

package verify

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"k8s.io/apimachinery/pkg/runtime/schema"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/chartrender"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/generate"
)

var backupClassKind = schema.GroupKind{Group: backupv1alpha1.GroupVersion.Group, Kind: "BackupClass"}

// releaseHint is how to fix a stamp that disagrees with the appVersion.
const releaseHint = "run `make generate`, which stamps it with the Chart.yaml appVersion"

// releaseProblems checks that everything generate stamps with the provider
// release carries the Chart.yaml appVersion, the release generate reads:
// the Provider's spec.release.version, the openeverest.io/provider-version
// of the chart's BackupClasses, and that of the BackupClasses in
// definition/, which the provider binary embeds. The image is built from
// the commit and the chart is packaged from it, so a stamp that disagrees
// ships a release that misreports itself, or a BackupClass its provider
// never accepts.
//
// With opts.ReleaseVersion set, the appVersion must also be that release.
// Without an appVersion, generate stamps nothing and nothing else is
// checked.
func releaseProblems(appVersion string, objects []chartrender.Object, opts Options) ([]string, error) {
	var problems []string
	if opts.ReleaseVersion != "" && appVersion != opts.ReleaseVersion {
		problems = append(problems, fmt.Sprintf(
			"Chart.yaml has appVersion %q, but the release is %s; run `make bump VERSION=%s` and commit the result before tagging",
			appVersion, opts.ReleaseVersion, opts.ReleaseVersion))
	}
	if appVersion == "" {
		return problems, nil
	}

	var classes []string
	for _, o := range objects {
		if !o.Own() {
			continue
		}
		what := fmt.Sprintf("%s %s (%s)", o.GroupKind.Kind, o.Name, o.Source)
		switch o.GroupKind {
		case providerKind:
			got, err := providerRelease(o.Manifest)
			if err != nil {
				return nil, fmt.Errorf("reading %s: %w", what, err)
			}
			if p := stampProblem(what, "spec.release.version", got, appVersion); p != "" {
				problems = append(problems, p)
			}
		case backupClassKind:
			classes = append(classes, o.Name)
			if p := stampProblem(what, backupv1alpha1.ProviderVersionAnnotation, o.Annotations[backupv1alpha1.ProviderVersionAnnotation], appVersion); p != "" {
				problems = append(problems, p)
			}
		}
	}

	if opts.DefinitionDir == "" {
		return problems, nil
	}
	embeddedProblems, err := shippedClassProblems(opts.DefinitionDir, classes, appVersion)
	if err != nil {
		return nil, err
	}
	return append(problems, embeddedProblems...), nil
}

// shippedClassProblems checks the BackupClasses the provider binary embeds:
// each must carry appVersion, and each class the chart renders must be one
// of them, since the provider claims only the classes it embeds.
func shippedClassProblems(definitionDir string, chartClasses []string, appVersion string) ([]string, error) {
	file := filepath.Join(definitionDir, generate.ShippedBackupClassesFile)
	data, err := os.ReadFile(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(chartClasses) == 0 {
			return nil, nil
		}
		return []string{fmt.Sprintf("the chart renders BackupClasses, but %s, which the provider binary embeds, is missing; run `make generate`", file)}, nil
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}

	shipped, err := decodeClasses(data)
	if err != nil {
		return nil, fmt.Errorf("decoding %s: %w", file, err)
	}
	var problems []string
	embedded := make(map[string]bool, len(shipped))
	for _, c := range shipped {
		embedded[c.Name] = true
		what := fmt.Sprintf("BackupClass %s (%s)", c.Name, file)
		if p := stampProblem(what, backupv1alpha1.ProviderVersionAnnotation, c.Annotations[backupv1alpha1.ProviderVersionAnnotation], appVersion); p != "" {
			problems = append(problems, p)
		}
	}
	for _, name := range chartClasses {
		if !embedded[name] {
			problems = append(problems, fmt.Sprintf("the chart renders BackupClass %s, but %s, which the provider binary embeds, does not hold it; run `make generate`", name, file))
		}
	}
	return problems, nil
}

// stampProblem describes the field of what holding got instead of want, or
// returns "" when they match.
func stampProblem(what, field, got, want string) string {
	switch got {
	case want:
		return ""
	case "":
		return fmt.Sprintf("%s has no %s, but Chart.yaml has appVersion %s; %s", what, field, want, releaseHint)
	default:
		return fmt.Sprintf("%s has %s %s, but Chart.yaml has appVersion %s; %s", what, field, got, want, releaseHint)
	}
}

// providerRelease returns the spec.release.version of the Provider manifest.
func providerRelease(manifest string) (string, error) {
	var p struct {
		Spec struct {
			Release struct {
				Version string `json:"version"`
			} `json:"release"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(manifest), &p); err != nil {
		return "", err
	}
	return p.Spec.Release.Version, nil
}

// shippedClass is the metadata of an embedded BackupClass.
type shippedClass struct {
	Name        string
	Annotations map[string]string
}

// decodeClasses decodes the metadata of the BackupClasses in a multi-document
// YAML file, the way the generated Shipped function does.
func decodeClasses(data []byte) ([]shippedClass, error) {
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var classes []shippedClass
	for {
		var doc struct {
			Metadata struct {
				Name        string            `json:"name"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		}
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return classes, nil
			}
			return nil, err
		}
		if doc.Metadata.Name == "" {
			continue
		}
		classes = append(classes, shippedClass{Name: doc.Metadata.Name, Annotations: doc.Metadata.Annotations})
	}
}
