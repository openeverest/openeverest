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
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
)

const recordNamespace = "openeverest-system"

func recordOf(release string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: recordNamespace, Name: "openeverest-release"},
		Data:       map[string]string{"release": release},
	}
}

func TestRunning(t *testing.T) {
	t.Parallel()

	rcs := []string{"2.0.0-rc.1", "2.0.0-rc.2"}
	testCases := []struct {
		name           string
		build, release string
		want           Target
		wantRelease    bool
	}{
		{
			name: "a release's build", build: "v2.0.1", release: "2.0.1",
			want: Target{
				Release: "2.0.1", UpgradableFrom: rcs, AcknowledgedFrom: "2.0.0-alpha.2",
				AcknowledgeValue: DefaultAcknowledgeValue,
			},
			wantRelease: true,
		},
		{
			name: "a release's build without the v prefix", build: "2.0.1", release: "2.0.1",
			want: Target{
				Release: "2.0.1", UpgradableFrom: rcs, AcknowledgedFrom: "2.0.0-alpha.2",
				AcknowledgeValue: DefaultAcknowledgeValue,
			},
			wantRelease: true,
		},
		{name: "a build of main", build: "v0.0.0-a1b2c3d", release: "2.0.1"},
		{name: "a dev build of a tree cut as a release", build: "v2.0.1-dev.1", release: "2.0.1"},
		{name: "a build without a version", build: "", release: "2.0.1"},
		{name: "a tree whose contract changed since its release", build: "v2.0.1", release: ""},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, ok := running(tc.build, "2.0.0-alpha.2", tc.release, rcs)

			assert.Equal(t, tc.wantRelease, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCheckRecorded(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		target       Target
		record       *corev1.ConfigMap
		wantRecorded string
		wantErr      string
	}{
		{name: "passes without a record", target: upgradableFromRCs()},
		{name: "passes with an empty record", target: upgradableFromRCs(), record: recordOf("")},
		{
			name: "passes for the same release", target: upgradableFromRCs(),
			record: recordOf("2.0.0"), wantRecorded: "2.0.0",
		},
		{
			name: "passes from a release it upgrades from", target: upgradableFromRCs(),
			record: recordOf("2.0.0-rc.2"), wantRecorded: "2.0.0-rc.2",
		},
		{
			name: "passes from the acknowledged release", target: acknowledging(upgradableFromRCs(), "2.0.0-beta.1"),
			record: recordOf("2.0.0-beta.1"), wantRecorded: "2.0.0-beta.1",
		},
		{
			name: "refuses a release it doesn't upgrade from", target: upgradableFromRCs(),
			record: recordOf("2.0.0-beta.1"), wantRecorded: "2.0.0-beta.1",
			wantErr: "OpenEverest 2.0.0 upgrades in place only from 2.0.0-rc.1, 2.0.0-rc.2, and this cluster runs " +
				"OpenEverest 2.0.0-beta.1: upgrade to one of those releases first. " +
				"To try the upgrade anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-beta.1.",
		},
		{
			name:   "refuses a fresh-install release over a release candidate",
			target: Target{Release: "2.0.0", AcknowledgeValue: DefaultAcknowledgeValue},
			record: recordOf("2.0.0-rc.2"), wantRecorded: "2.0.0-rc.2",
			wantErr: "OpenEverest 2.0.0 needs a fresh install: it can't upgrade OpenEverest 2.0.0-rc.2 in place. " +
				"Back up your databases, uninstall OpenEverest and its CRDs, then install 2.0.0. " +
				"To try the upgrade anyway, set upgrade.acknowledgeUnsupportedFrom=2.0.0-rc.2.",
		},
		{
			name: "refuses a rollback from a newer release", target: upgradableFromRCs(),
			record: recordOf("2.1.0"), wantRecorded: "2.1.0",
			wantErr: "OpenEverest 2.0.0 is older than OpenEverest 2.1.0, which this cluster runs: " +
				"rolling back or downgrading in place isn't supported. " +
				"To try it anyway, set upgrade.acknowledgeUnsupportedFrom=2.1.0.",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var objs []client.Object
			if tc.record != nil {
				objs = append(objs, tc.record)
			}
			c := newV1Client(t, interceptor.Funcs{}, objs...)

			recorded, err := CheckRecorded(t.Context(), c, recordNamespace, tc.target)

			assert.Equal(t, tc.wantRecorded, recorded)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			_, refused := errors.AsType[*RefusedError](err)
			require.True(t, refused, "a *RefusedError, got %v", err)
			assert.Equal(t, tc.wantErr, err.Error())
		})
	}
}

func TestCheckRecordedFailsOnARefusedRead(t *testing.T) {
	t.Parallel()
	c := newV1Client(t, interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, key.Name, errors.New("no"))
		},
	})

	_, err := CheckRecorded(t.Context(), c, recordNamespace, upgradableFromRCs())

	require.Error(t, err)
	assert.True(t, apierrors.IsForbidden(err))
	_, refused := errors.AsType[*RefusedError](err)
	assert.False(t, refused, "a failed read isn't a refusal")
}

func TestRecord(t *testing.T) {
	t.Parallel()

	owner := metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "openeverest-controller", UID: "new"}
	stale := metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "openeverest-controller", UID: "old"}
	owned := func(cm *corev1.ConfigMap, refs ...metav1.OwnerReference) *corev1.ConfigMap {
		cm.OwnerReferences = refs
		return cm
	}
	testCases := []struct {
		name       string
		record     *corev1.ConfigMap
		owner      *metav1.OwnerReference
		wantOwners []metav1.OwnerReference
	}{
		{name: "creates the record"},
		{name: "creates the record, owned", owner: &owner, wantOwners: []metav1.OwnerReference{owner}},
		{name: "moves the record", record: recordOf("2.0.0-rc.2")},
		{
			name: "moves the record, adding its owner", record: owned(recordOf("2.0.0-rc.2"), stale), owner: &owner,
			wantOwners: []metav1.OwnerReference{stale, owner},
		},
		{name: "keeps a record that holds the release", record: recordOf("2.0.0")},
		{
			name: "owns a record that holds the release", record: recordOf("2.0.0"), owner: &owner,
			wantOwners: []metav1.OwnerReference{owner},
		},
		{
			name: "keeps a record that holds the release and its owner", record: owned(recordOf("2.0.0"), owner),
			owner: &owner, wantOwners: []metav1.OwnerReference{owner},
		},
		{name: "fills a record without data", record: &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: recordNamespace, Name: "openeverest-release"},
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var objs []client.Object
			if tc.record != nil {
				objs = append(objs, tc.record)
			}
			c := newV1Client(t, interceptor.Funcs{}, objs...)

			require.NoError(t, Record(t.Context(), c, recordNamespace, "2.0.0", tc.owner))

			cm := &corev1.ConfigMap{}
			require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: recordNamespace, Name: contract.ReleaseConfigMap}, cm))
			assert.Equal(t, map[string]string{contract.ReleaseKey: "2.0.0"}, cm.Data)
			assert.Equal(t, tc.wantOwners, cm.OwnerReferences)
		})
	}
}

func TestRecordOwner(t *testing.T) {
	t.Parallel()

	t.Run("the controller's Deployment", func(t *testing.T) {
		t.Parallel()
		d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Namespace: recordNamespace, Name: "openeverest-controller", UID: types.UID("d-uid"),
		}}
		c := newV1Client(t, interceptor.Funcs{}, d)

		owner, err := RecordOwner(t.Context(), c, recordNamespace, "openeverest-controller")

		require.NoError(t, err)
		assert.Equal(t, &metav1.OwnerReference{
			APIVersion: "apps/v1", Kind: "Deployment", Name: "openeverest-controller", UID: "d-uid",
		}, owner)
	})
	t.Run("no Deployment", func(t *testing.T) {
		t.Parallel()
		c := newV1Client(t, interceptor.Funcs{})

		owner, err := RecordOwner(t.Context(), c, recordNamespace, "openeverest-controller")

		require.NoError(t, err)
		assert.Nil(t, owner)
	})
}
