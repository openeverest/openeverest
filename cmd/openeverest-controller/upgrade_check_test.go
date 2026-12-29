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
	"context"
	"errors"
	"flag"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

func TestParseUpgradeCheckFlags(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		args        []string
		wantTarget  upgrade.Target
		wantTimeout time.Duration
		wantErr     error
		wantAnyErr  bool
	}{
		{
			name:        "a release that needs a fresh install",
			args:        []string{"--release=2.0.0-alpha.2", "--upgradable-from="},
			wantTarget:  upgrade.Target{Release: "2.0.0-alpha.2", AcknowledgeValue: upgrade.DefaultAcknowledgeValue},
			wantTimeout: time.Minute,
		},
		{
			name: "every flag",
			args: []string{
				"--release=2.0.0",
				"--upgradable-from=2.0.0-rc.1, 2.0.0-rc.2,,",
				"--acknowledge-unsupported-from=2.0.0-alpha.2",
				"--acknowledge-value=openeverest-crds.upgrade.acknowledgeUnsupportedFrom",
				"--timeout=30s",
				"--zap-log-level=debug",
			},
			wantTarget: upgrade.Target{
				Release:          "2.0.0",
				UpgradableFrom:   []string{"2.0.0-rc.1", "2.0.0-rc.2"},
				AcknowledgedFrom: "2.0.0-alpha.2",
				AcknowledgeValue: "openeverest-crds.upgrade.acknowledgeUnsupportedFrom",
			},
			wantTimeout: 30 * time.Second,
		},
		{name: "no release", args: []string{"--upgradable-from=2.0.0-rc.1"}, wantAnyErr: true},
		{name: "a release that is not a SemVer version", args: []string{"--release=v2.0.0"}, wantAnyErr: true},
		{name: "help", args: []string{"--help"}, wantErr: flag.ErrHelp},
		{name: "an unknown flag", args: []string{"--release=2.0.0", "--force"}, wantAnyErr: true},
		{name: "a stray argument", args: []string{"--release=2.0.0", "now"}, wantAnyErr: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := parseUpgradeCheckFlags(tc.args, io.Discard)

			switch {
			case tc.wantErr != nil:
				require.ErrorIs(t, err, tc.wantErr)
			case tc.wantAnyErr:
				require.Error(t, err)
			default:
				require.NoError(t, err)
				assert.Equal(t, tc.wantTarget, cfg.target)
				assert.Equal(t, tc.wantTimeout, cfg.timeout)
			}
		})
	}
}

func TestRunUpgradeCheckRefusesBadFlags(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := runUpgradeCheck([]string{"--release=latest"}, &stdout, &stderr)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout.String())
	assert.Equal(t, "upgrade-check: --release must be a SemVer version, got \"latest\"\n", stderr.String())
}

func TestUpgradeCheck(t *testing.T) {
	t.Parallel()

	alpha1 := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
		Name:   "instances.core.openeverest.io",
		Labels: map[string]string{"openeverest.io/crd": "true", "openeverest.io/version": "2.0.0-alpha.1"},
	}}
	stale := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
		Name:   "providers.core.openeverest.io",
		Labels: map[string]string{"everest.percona.com/crd": "true", "everest.percona.com/version": "2.0.0-alpha.1"},
	}}
	forbidden := interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return apierrors.NewForbidden(
				schema.GroupResource{Group: "apiextensions.k8s.io", Resource: "customresourcedefinitions"}, "", errors.New("no"),
			)
		},
	}
	v1Namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "everest-system"}}
	v1Operator := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "everest-operator", Namespace: "everest-system"}}
	switchedNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "everest-system", Annotations: map[string]string{contract.SwitchedAnnotation: "a0b1c2"},
	}}
	freshInstall := upgrade.Target{Release: "2.0.0-alpha.2", AcknowledgeValue: upgrade.DefaultAcknowledgeValue}
	testCases := []struct {
		name       string
		objs       []client.Object
		funcs      interceptor.Funcs
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "nothing installed",
			wantCode:   exitUpgradeSupported,
			wantStdout: "OpenEverest 2.0.0-alpha.2 can replace the release this cluster runs, if any, in place.\n",
		},
		{
			name:     "a release it can't upgrade",
			objs:     []client.Object{alpha1},
			wantCode: exitUpgradeRefused,
			wantStderr: "OpenEverest 2.0.0-alpha.2 needs a fresh install: it can't upgrade OpenEverest 2.0.0-alpha.1 in place. " +
				"Back up your databases, uninstall OpenEverest and its CRDs, then install 2.0.0-alpha.2. " +
				"To try the upgrade anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-alpha.1.\n",
		},
		{
			name:     "stale CRDs",
			objs:     []client.Object{stale},
			wantCode: exitUpgradeRefused,
			wantStderr: "OpenEverest 2.0.0-alpha.2 can't be installed over CRDs that an earlier pre-release of OpenEverest 2 left, " +
				"which carry the everest.percona.com/crd or everest.percona.com/version label: providers.core.openeverest.io. " +
				"Back up your databases, uninstall OpenEverest and delete these CRDs, then install 2.0.0-alpha.2.\n",
		},
		{
			name:     "OpenEverest v1",
			objs:     []client.Object{v1Namespace, v1Operator},
			wantCode: exitUpgradeRefused,
			wantStderr: "OpenEverest v1 runs in this cluster: the Deployment everest-operator is in the Namespace everest-system. " +
				"OpenEverest 2 can't be installed next to it, nor over it with helm upgrade: " +
				"only openeverest-v1-to-v2 moves an installation from v1 to v2. " +
				"See https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/\n",
		},
		{
			name:       "OpenEverest v1 that openeverest-v1-to-v2 switches",
			objs:       []client.Object{switchedNamespace, v1Operator},
			wantCode:   exitUpgradeSupported,
			wantStdout: "OpenEverest 2.0.0-alpha.2 can replace the release this cluster runs, if any, in place.\n",
		},
		{
			name:       "the check fails",
			funcs:      forbidden,
			wantCode:   exitError,
			wantStderr: "is forbidden",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			testScheme := runtime.NewScheme()
			require.NoError(t, apiextensionsv1.AddToScheme(testScheme))
			require.NoError(t, clientgoscheme.AddToScheme(testScheme))
			// The fake client writes to the objects it stores: give each
			// case copies of its own.
			objs := make([]client.Object, 0, len(tc.objs))
			for _, o := range tc.objs {
				objs = append(objs, o.DeepCopyObject().(client.Object)) //nolint:forcetypeassert // a copy of a client.Object
			}
			c := fake.NewClientBuilder().WithScheme(testScheme).WithObjects(objs...).WithInterceptorFuncs(tc.funcs).Build()
			var stdout, stderr bytes.Buffer

			code := upgradeCheck(t.Context(), c, freshInstall, &stdout, &stderr)

			assert.Equal(t, tc.wantCode, code)
			assert.Equal(t, tc.wantStdout, stdout.String())
			switch {
			case tc.wantStderr == "":
				assert.Empty(t, stderr.String())
			case tc.wantCode == exitUpgradeRefused:
				assert.Equal(t, tc.wantStderr, stderr.String())
			default:
				assert.Contains(t, stderr.String(), tc.wantStderr)
			}
		})
	}
}
