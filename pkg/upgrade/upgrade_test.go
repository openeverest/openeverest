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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.WithWatch { //nolint:ireturn
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
}

func crd(name string, labels map[string]string) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

// coreCRD is a core CRD that carries release in the openeverest.io/version
// label.
func coreCRD(name, release string) *apiextensionsv1.CustomResourceDefinition {
	return crd(name, map[string]string{"everest.percona.com/crd": "true", "openeverest.io/version": release})
}

// alpha1CRD is a core CRD of 2.0.0-alpha.1, which carries only the
// everest.percona.com/version label.
func alpha1CRD(name string) *apiextensionsv1.CustomResourceDefinition {
	return crd(name, map[string]string{"everest.percona.com/crd": "true", "everest.percona.com/version": "2.0.0-alpha.1"})
}

// freshInstall is a release that needs a fresh install.
func freshInstall() Target {
	return Target{Release: "2.0.0-alpha.2"}
}

// upgradableFromRCs is a release that upgrades in place from two others.
func upgradableFromRCs() Target {
	return Target{Release: "2.0.0", UpgradableFrom: []string{"2.0.0-rc.1", "2.0.0-rc.2"}}
}

func acknowledging(t Target, release string) Target {
	t.AcknowledgedFrom = release
	return t
}

// The cases follow the everest-crds chart's suite for its render-time check,
// test/upgrade-check in openeverest/helm-charts, which must agree with Check.
// A chart without the openeverest.io/upgradable-from annotation, which that
// suite also covers, renders no hook Job, so it has no counterpart here.
func TestCheck(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		target Target
		objs   []client.Object
		// wantErr is the whole message, or wantPattern a pattern it matches
		// when it names releases in the order the CRDs are listed.
		wantErr     string
		wantPattern string
		want        *RefusedError
	}{
		{
			name:   "passes when OpenEverest is not installed",
			target: freshInstall(),
		},
		{
			name:   "passes when the cluster runs this release",
			target: freshInstall(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-alpha.2")},
		},
		{
			name:   "refuses a fresh-install release over the CRDs of 2.0.0-alpha.1, which carry only everest.percona.com/version",
			target: freshInstall(),
			objs:   []client.Object{alpha1CRD("instances.core.openeverest.io"), alpha1CRD("providers.core.openeverest.io")},
			wantErr: "OpenEverest 2.0.0-alpha.2 needs a fresh install: it can't upgrade OpenEverest 2.0.0-alpha.1 in place. " +
				"Back up your databases, uninstall OpenEverest and its CRDs, then install 2.0.0-alpha.2. " +
				"To try the upgrade anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-alpha.1.",
			want: &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.0.0-alpha.1"}},
		},
		{
			name:   "passes from a release the list names",
			target: upgradableFromRCs(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-rc.2")},
		},
		{
			name:   "refuses a release the list does not name",
			target: upgradableFromRCs(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-alpha.2")},
			wantErr: "OpenEverest 2.0.0 upgrades in place only from 2.0.0-rc.1, 2.0.0-rc.2, and this cluster runs " +
				"OpenEverest 2.0.0-alpha.2: upgrade to one of those releases first. " +
				"To try the upgrade anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-alpha.2.",
			want: &RefusedError{
				Release: "2.0.0", UpgradableFrom: []string{"2.0.0-rc.1", "2.0.0-rc.2"}, Installed: []string{"2.0.0-alpha.2"},
			},
		},
		{
			name:   "passes an upgrade acknowledged for the installed release",
			target: acknowledging(freshInstall(), "2.0.0-alpha.1"),
			objs:   []client.Object{alpha1CRD("instances.core.openeverest.io"), alpha1CRD("providers.core.openeverest.io")},
		},
		{
			name:        "refuses an upgrade acknowledged for another release",
			target:      acknowledging(freshInstall(), "2.0.0-dev.4"),
			objs:        []client.Object{alpha1CRD("instances.core.openeverest.io"), alpha1CRD("providers.core.openeverest.io")},
			wantPattern: `can't upgrade OpenEverest 2\.0\.0-alpha\.1 in place`,
			want:        &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.0.0-alpha.1"}},
		},
		{
			name:   "reads openeverest.io/version before everest.percona.com/version",
			target: freshInstall(),
			objs: []client.Object{crd("instances.core.openeverest.io", map[string]string{
				"everest.percona.com/crd":     "true",
				"everest.percona.com/version": "2.0.0-alpha.1",
				"openeverest.io/version":      "2.0.0-alpha.2",
			})},
		},
		{
			name:   "ignores CRDs that are not OpenEverest's core CRDs, or carry no release",
			target: freshInstall(),
			objs: []client.Object{
				// OpenEverest 1.x, which can run next to 2.x during a migration.
				crd("databaseclusters.everest.percona.com", map[string]string{
					"everest.percona.com/crd": "true", "everest.percona.com/version": "1.14.0",
				}),
				// An extension's CRD in an openeverest.io group.
				crd("widgets.example.openeverest.io", map[string]string{"openeverest.io/version": "0.3.0"}),
				crd("instances.core.openeverest.io", map[string]string{"everest.percona.com/crd": "true"}),
			},
		},
		{
			name:   "names every release the installed core CRDs carry",
			target: Target{Release: "2.0.0-alpha.3"},
			objs: []client.Object{
				alpha1CRD("instances.core.openeverest.io"),
				coreCRD("backups.backup.openeverest.io", "2.0.0-alpha.2"),
				coreCRD("providers.core.openeverest.io", "2.0.0-alpha.2"),
			},
			wantPattern: `can't upgrade OpenEverest (2\.0\.0-alpha\.1, 2\.0\.0-alpha\.2|2\.0\.0-alpha\.2, 2\.0\.0-alpha\.1) in place`,
			want:        &RefusedError{Release: "2.0.0-alpha.3", Installed: []string{"2.0.0-alpha.1", "2.0.0-alpha.2"}},
		},
		{
			name:   "refuses a fresh-install release older than the one installed",
			target: freshInstall(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-alpha.3")},
			wantErr: "OpenEverest 2.0.0-alpha.2 is older than OpenEverest 2.0.0-alpha.3, which this cluster runs: " +
				"rolling back or downgrading in place isn't supported. " +
				"To try it anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-alpha.3.",
			want: &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.0.0-alpha.3"}, Downgrade: true},
		},
		{
			name:   "refuses rolling back to a release older than the one installed",
			target: upgradableFromRCs(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.1")},
			wantErr: "OpenEverest 2.0.0 is older than OpenEverest 2.0.1, which this cluster runs: " +
				"rolling back or downgrading in place isn't supported. " +
				"To try it anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.1.",
			want: &RefusedError{
				Release: "2.0.0", UpgradableFrom: []string{"2.0.0-rc.1", "2.0.0-rc.2"}, Installed: []string{"2.0.1"}, Downgrade: true,
			},
		},
		{
			name:   "names only the newer releases on a downgrade",
			target: freshInstall(),
			objs: []client.Object{
				alpha1CRD("instances.core.openeverest.io"),
				coreCRD("backups.backup.openeverest.io", "2.0.0-alpha.3"),
				coreCRD("providers.core.openeverest.io", "2.0.0-beta.1"),
			},
			wantPattern: `^OpenEverest 2\.0\.0-alpha\.2 is older than OpenEverest ` +
				`(2\.0\.0-alpha\.3, 2\.0\.0-beta\.1|2\.0\.0-beta\.1, 2\.0\.0-alpha\.3), which this cluster runs`,
			want: &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.0.0-alpha.3", "2.0.0-beta.1"}, Downgrade: true},
		},
		{
			name:   "passes a downgrade acknowledged for the installed release",
			target: acknowledging(freshInstall(), "2.0.0-alpha.3"),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-alpha.3")},
		},
		{
			name:   "refuses a downgrade acknowledged for another release",
			target: acknowledging(upgradableFromRCs(), "2.0.1"),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.2")},
			wantErr: "OpenEverest 2.0.0 is older than OpenEverest 2.0.2, which this cluster runs: " +
				"rolling back or downgrading in place isn't supported. " +
				"To try it anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.2.",
			want: &RefusedError{
				Release: "2.0.0", UpgradableFrom: []string{"2.0.0-rc.1", "2.0.0-rc.2"}, Installed: []string{"2.0.2"}, Downgrade: true,
			},
		},
		{
			name:   "orders pre-releases by SemVer precedence, which puts 2.0.0-dev.4 above 2.0.0-alpha.2",
			target: freshInstall(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.0.0-dev.4")},
			wantErr: "OpenEverest 2.0.0-alpha.2 is older than OpenEverest 2.0.0-dev.4, which this cluster runs: " +
				"rolling back or downgrading in place isn't supported. " +
				"To try it anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-dev.4.",
			want: &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.0.0-dev.4"}, Downgrade: true},
		},
		{
			name:   "never takes a release that is not a SemVer version for a newer one",
			target: freshInstall(),
			objs:   []client.Object{coreCRD("instances.core.openeverest.io", "2.1")},
			wantPattern: `^OpenEverest 2\.0\.0-alpha\.2 needs a fresh install: it can't upgrade OpenEverest 2\.1 in place\. ` +
				`.* set upgrade\.acknowledgeUnsupportedFrom=2\.1\.$`,
			want: &RefusedError{Release: "2.0.0-alpha.2", Installed: []string{"2.1"}},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newClient(t, interceptor.Funcs{}, tc.objs...)

			err := Check(t.Context(), c, tc.target)

			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			refused, ok := errors.AsType[*RefusedError](err)
			require.True(t, ok, "want a *RefusedError, got %v", err)
			assert.Equal(t, tc.want.Release, refused.Release)
			assert.Equal(t, tc.want.UpgradableFrom, refused.UpgradableFrom)
			assert.ElementsMatch(t, tc.want.Installed, refused.Installed)
			assert.Equal(t, tc.want.Downgrade, refused.Downgrade)
			assert.Equal(t, DefaultAcknowledgeValue, refused.Value)
			if tc.wantErr != "" {
				assert.Equal(t, tc.wantErr, err.Error())
			}
			if tc.wantPattern != "" {
				assert.Regexp(t, tc.wantPattern, err.Error())
			}
		})
	}
}

func TestCheckNamesTheAcknowledgeValue(t *testing.T) {
	t.Parallel()

	c := newClient(t, interceptor.Funcs{}, alpha1CRD("instances.core.openeverest.io"))
	target := freshInstall()
	target.AcknowledgeValue = "everest-crds.upgrade.acknowledgeUnsupportedFrom"

	err := Check(t.Context(), c, target)

	require.Error(t, err)
	assert.Equal(t, "OpenEverest 2.0.0-alpha.2 needs a fresh install: it can't upgrade OpenEverest 2.0.0-alpha.1 in place. "+
		"Back up your databases, uninstall OpenEverest and its CRDs, then install 2.0.0-alpha.2. "+
		"To try the upgrade anyway, set everest-crds.upgrade.acknowledgeUnsupportedFrom=2.0.0-alpha.1.",
		err.Error(),
	)
}

func TestCheckReportsListErrors(t *testing.T) {
	t.Parallel()

	funcs := interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return apierrors.NewForbidden(
				schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}, "", errors.New("no"),
			)
		},
	}
	c := newClient(t, funcs, alpha1CRD("instances.core.openeverest.io"))

	err := Check(t.Context(), c, freshInstall())

	require.Error(t, err)
	_, refused := errors.AsType[*RefusedError](err)
	assert.False(t, refused)
	assert.True(t, apierrors.IsForbidden(err))
}

func TestCheckFollowsListPages(t *testing.T) {
	t.Parallel()

	var continues []string
	funcs := interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			listOpts := &client.ListOptions{}
			listOpts.ApplyOptions(opts)
			continues = append(continues, listOpts.Continue)
			if err := cl.List(ctx, list, opts...); err != nil {
				return err
			}
			// One CRD per page.
			partial, ok := list.(*metav1.PartialObjectMetadataList)
			require.True(t, ok)
			require.Len(t, partial.Items, 2)
			if listOpts.Continue == "" {
				partial.Items = partial.Items[:1]
				partial.Continue = "page-2"
			} else {
				partial.Items = partial.Items[1:]
			}
			return nil
		},
	}
	c := newClient(t, funcs,
		coreCRD("instances.core.openeverest.io", "2.0.0-alpha.2"),
		alpha1CRD("providers.core.openeverest.io"),
	)

	err := Check(t.Context(), c, freshInstall())

	assert.Equal(t, []string{"", "page-2"}, continues)
	refused, ok := errors.AsType[*RefusedError](err)
	require.True(t, ok, "want a *RefusedError, got %v", err)
	assert.Equal(t, []string{"2.0.0-alpha.1"}, refused.Installed)
}

func TestCheckNeverWrites(t *testing.T) {
	t.Parallel()

	writes := 0
	write := func() error {
		writes++
		return errors.New("Check must not write")
	}
	funcs := interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return write() },
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error { return write() },
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return write()
		},
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return write() },
	}
	c := newClient(t, funcs, alpha1CRD("instances.core.openeverest.io"))

	require.Error(t, Check(t.Context(), c, freshInstall()))
	assert.Zero(t, writes)
}
