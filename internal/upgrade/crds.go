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

package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/api/v2/crds"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// UpgradeDocsURL is the page that explains how to upgrade OpenEverest with
// Helm, the CRDs first.
const UpgradeDocsURL = "https://openeverest.io/docs/current/upgrade/upgrade_with_helm/"

// contractVersion is the contract version the core CRDs must carry at
// least: this core's, contract.Version. It is a string var only so that a
// test build can set it with -ldflags -X, as the compat e2e suite does to
// run this checkout's core as an older release.
//
//nolint:gochecknoglobals // set only at build time.
var contractVersion = contract.Version

// CoreCRDs returns the names of the CRDs this core serves, sorted: those
// it is built with, embedded in api/crds, one file per CRD named
// <group>_<plural>.yaml.
func CoreCRDs() ([]string, error) {
	files, err := fs.Glob(crds.CRDs, "*.openeverest.io_*.yaml")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		group, plural, ok := strings.Cut(strings.TrimSuffix(path.Base(f), ".yaml"), "_")
		if !ok {
			return nil, fmt.Errorf("the embedded CRD file %s isn't named <group>_<plural>.yaml", f)
		}
		names = append(names, plural+"."+group)
	}
	if len(names) == 0 {
		return nil, errors.New("no CRD is embedded in api/crds")
	}
	slices.Sort(names)
	return names, nil
}

// CRDsError is the error CheckCRDs returns when core would run on CRDs
// older than it needs.
type CRDsError struct {
	// Required is the contract version the CRDs must carry at least.
	Required string
	// Missing are the core CRDs the cluster lacks.
	Missing []string
	// Older maps each core CRD that carries an older contract version, or
	// none, to the version it carries.
	Older map[string]string
	// Namespace is the namespace core runs in, for the command, or "".
	Namespace string
	// Release is the release core was built as, the openeverest-crds chart
	// version to install, or "" for a development build.
	Release string
}

// CRDsChart is the OCI reference of the openeverest-crds chart. The
// command in CRDsError's message installs it from there rather than from a
// Helm repository alias, whose name may point elsewhere: v1 users have the
// alias openeverest for v1's charts.
const CRDsChart = "oci://ghcr.io/openeverest/charts/openeverest-crds"

func (e *CRDsError) Error() string {
	var problems []string
	if len(e.Missing) > 0 {
		problems = append(problems, "missing: "+strings.Join(e.Missing, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(e.Older)) {
		v := e.Older[name]
		if v == "" {
			v = "no contract version"
		}
		problems = append(problems, fmt.Sprintf("%s carries %s", name, v))
	}
	namespace := e.Namespace
	if namespace == "" {
		namespace = "<namespace>"
	}
	versionFlag := ""
	if e.Release != "" {
		versionFlag = " --version " + e.Release
	}
	return fmt.Sprintf("OpenEverest needs its CRDs at contract version %s or newer (%s). "+
		"Upgrade the CRDs first: helm upgrade --install openeverest-crds %s%s --namespace %s --take-ownership. See %s",
		e.Required, strings.Join(problems, "; "), CRDsChart, versionFlag, namespace, UpgradeDocsURL)
}

// releaseVersion returns the release a binary built as buildVersion (its
// internal/version.Version, such as v2.0.1) is, without the "v": the
// version of the charts it ships in. It returns "" for a development
// build: a build without a valid version, the 0.0.0 a build without
// RELEASE_VERSION carries, a contract development value (contract.IsDevelopment)
// or a dev pre-release such as 2.0.0-dev.4.
func releaseVersion(buildVersion string) string {
	v := strings.TrimPrefix(buildVersion, "v")
	if !contract.Valid(v) || strings.HasPrefix(v, "0.0.0") || contract.IsDevelopment(v) {
		return ""
	}
	pre, _, _ := strings.Cut(v, "+")
	if _, pre, ok := strings.Cut(pre, "-"); ok && slices.Contains(strings.Split(pre, "."), "dev") {
		return ""
	}
	return v
}

// CheckCRDs returns a *CRDsError when a CRD this core serves (CoreCRDs) is
// missing, or carries in contract.VersionAnnotation a contract version
// older than this core's, by SemVer precedence (contract.Compare). An
// equal or newer version passes: a patch release keeps its line's
// contract version, so upgrading core alone within a line passes, and so
// does upgrading the CRDs first. namespace, core's, only goes into the
// message.
//
// A development build compares the same way. Its contract version is the
// development value of its tree, such as 2.0.0-alpha.2.next, which the
// CRDs of the same tree carry too, so make deploy and Tilt pass; on the
// CRDs of the release before, whose contract changed since, it refuses.
//
// A read the caller may not make fails the check with an error that is not
// a *CRDsError: the check fails closed. Every authenticated identity may
// get the core CRDs by name, through the chart's openeverest-crd-reader
// ClusterRole. CheckCRDs never writes.
func CheckCRDs(ctx context.Context, r client.Reader, namespace string) error {
	return checkCRDs(ctx, r, namespace, contractVersion)
}

func checkCRDs(ctx context.Context, r client.Reader, namespace, required string) error {
	names, err := CoreCRDs()
	if err != nil {
		return err
	}
	e := &CRDsError{
		Required: required, Older: map[string]string{}, Namespace: namespace,
		Release: releaseVersion(version.Version),
	}
	for _, name := range names {
		crd := &metav1.PartialObjectMetadata{}
		crd.SetGroupVersionKind(apiextensionsv1.SchemeGroupVersion.WithKind("CustomResourceDefinition"))
		err := r.Get(ctx, client.ObjectKey{Name: name}, crd)
		if apierrors.IsNotFound(err) {
			e.Missing = append(e.Missing, name)
			continue
		}
		if err != nil {
			return fmt.Errorf("check the core CRDs: get the CRD %s: %w", name, err)
		}
		if v := crd.GetAnnotations()[contract.VersionAnnotation]; contract.Compare(v, required) < 0 {
			e.Older[name] = v
		}
	}
	if len(e.Missing) > 0 || len(e.Older) > 0 {
		return e
	}
	return nil
}
