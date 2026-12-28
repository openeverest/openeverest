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

// Package upgrade checks whether the OpenEverest release a cluster runs can
// be replaced in place by another one. Each release lists the releases it
// upgrades in place from; an empty list means it needs a fresh install.
// Replacing the CRDs of any other release, or of a newer one, can leave
// objects that the new CRDs no longer describe.
//
// The everest-crds chart runs the same check twice: when it renders, with
// Helm's lookup, and in a hook Job that runs the controller's upgrade-check
// subcommand. The Job covers what never renders against the cluster: Argo
// CD syncs and helm rollback. The two must agree, messages included.
//
// Check only reads.
package upgrade

import (
	"context"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
)

// DefaultAcknowledgeValue is the everest-crds chart's value that names an
// installed release to replace anyway.
const DefaultAcknowledgeValue = "upgrade.acknowledgeUnsupportedFrom"

// legacyVersionLabel is the only release label the CRDs of 2.0.0-alpha.1
// carry.
const legacyVersionLabel = "everest.percona.com/version"

// coreGroupSuffix ends the name of every core CRD, <plural>.<group>: each
// core group is a subdomain of openeverest.io.
const coreGroupSuffix = ".openeverest.io"

// listPageSize bounds the CRDs one list call returns.
const listPageSize = 500

// Target is the release replacing the one the cluster runs.
type Target struct {
	// Release is the OpenEverest release being installed, upgraded or
	// rolled back to.
	Release string
	// UpgradableFrom lists the releases Release upgrades in place from.
	// Empty, Release needs a fresh install.
	UpgradableFrom []string
	// AcknowledgedFrom is an installed release to replace anyway.
	AcknowledgedFrom string
	// AcknowledgeValue is the Helm value that sets AcknowledgedFrom, which
	// the error names. Empty, it is DefaultAcknowledgeValue.
	AcknowledgeValue string
}

// RefusedError is the error Check returns when the cluster runs a release
// that Target.Release can't replace in place. Its message is the one the
// everest-crds chart fails its render with.
type RefusedError struct {
	// Release is Target.Release.
	Release string
	// UpgradableFrom is Target.UpgradableFrom.
	UpgradableFrom []string
	// Installed lists the installed releases refused, in the order the
	// CRDs carrying them were listed. On a Downgrade, only those newer than
	// Release.
	Installed []string
	// Downgrade is set when a release refused is newer than Release by
	// SemVer precedence.
	Downgrade bool
	// Value is the Helm value that acknowledges an installed release.
	Value string
}

func (e *RefusedError) Error() string {
	installed := strings.Join(e.Installed, ", ")
	if e.Downgrade {
		return fmt.Sprintf("OpenEverest %s is older than OpenEverest %s, which this cluster runs: "+
			"rolling back or downgrading in place isn't supported. To try it anyway, set %s=%s.",
			e.Release, installed, e.Value, e.Installed[0],
		)
	}
	anyway := fmt.Sprintf("To try the upgrade anyway, set %s=%s.", e.Value, e.Installed[0])
	if len(e.UpgradableFrom) == 0 {
		return fmt.Sprintf("OpenEverest %s needs a fresh install: it can't upgrade OpenEverest %s in place. "+
			"Back up your databases, uninstall OpenEverest and its CRDs, then install %s. %s",
			e.Release, installed, e.Release, anyway,
		)
	}
	return fmt.Sprintf("OpenEverest %s upgrades in place only from %s, and this cluster runs OpenEverest %s: "+
		"upgrade to one of those releases first. %s",
		e.Release, strings.Join(e.UpgradableFrom, ", "), installed, anyway,
	)
}

// Check returns a *RefusedError when the cluster runs a release that t
// can't replace in place, or nil. The installed release is the
// openeverest.io/version label of each core CRD, a CRD of an
// openeverest.io group with the everest.percona.com/crd label, or else its
// everest.percona.com/version label; CRDs with neither are skipped. Check
// passes when there are none, as on a fresh install, and when each one is
// t.Release, listed in t.UpgradableFrom, or t.AcknowledgedFrom. A refused
// release newer than t.Release makes the error a downgrade that names only
// the newer releases; a release that isn't a SemVer version is never newer.
// Check never writes.
func Check(ctx context.Context, r client.Reader, t Target) error {
	installed, err := installedReleases(ctx, r)
	if err != nil {
		return fmt.Errorf("list CustomResourceDefinitions: %w", err)
	}
	var refused, newer []string
	for _, v := range installed {
		if v == t.Release || slices.Contains(t.UpgradableFrom, v) || v == t.AcknowledgedFrom {
			continue
		}
		refused = append(refused, v)
		if contract.Valid(v) && contract.Valid(t.Release) && contract.Compare(v, t.Release) > 0 {
			newer = append(newer, v)
		}
	}
	if len(refused) == 0 {
		return nil
	}
	refusal := &RefusedError{
		Release:        t.Release,
		UpgradableFrom: t.UpgradableFrom,
		Installed:      refused,
		Value:          t.AcknowledgeValue,
	}
	if refusal.Value == "" {
		refusal.Value = DefaultAcknowledgeValue
	}
	if len(newer) > 0 {
		refusal.Installed, refusal.Downgrade = newer, true
	}
	return refusal
}

// installedReleases returns the releases the core CRDs carry, each once, in
// the order the CRDs are listed.
func installedReleases(ctx context.Context, r client.Reader) ([]string, error) {
	var releases []string
	continueToken := ""
	for {
		list := &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   "apiextensions.k8s.io",
			Version: "v1",
			Kind:    "CustomResourceDefinitionList",
		})
		if err := r.List(ctx, list, client.Limit(listPageSize), client.Continue(continueToken)); err != nil {
			return nil, err
		}
		for _, crd := range list.Items {
			if _, core := crd.Labels[common.PerconaEverestCRDLabel]; !core || !strings.HasSuffix(crd.Name, coreGroupSuffix) {
				continue
			}
			release := crd.Labels[contract.CoreVersionKey]
			if release == "" {
				release = crd.Labels[legacyVersionLabel]
			}
			if release != "" && !slices.Contains(releases, release) {
				releases = append(releases, release)
			}
		}
		continueToken = list.Continue
		if continueToken == "" {
			return releases, nil
		}
	}
}
