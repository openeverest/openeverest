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
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// Running returns the Target of a controller built as buildVersion (its
// internal/version.Version, such as v2.0.0) that acknowledges replacing
// acknowledged, and true; or false for a development build, whose version
// isn't the Release its tree was cut as: a build of main, a feature or dev
// build, or a build without a version. Only a release's own build knows
// its upgrade path.
func Running(buildVersion, acknowledged string) (Target, bool) {
	var from []string
	for r := range strings.SplitSeq(upgradableFrom, ",") {
		if r = strings.TrimSpace(r); r != "" {
			from = append(from, r)
		}
	}
	return running(buildVersion, acknowledged, Release, from)
}

func running(buildVersion, acknowledged, release string, upgradableFrom []string) (Target, bool) {
	if release == "" || strings.TrimPrefix(buildVersion, "v") != release {
		return Target{}, false
	}
	return Target{
		Release:          release,
		UpgradableFrom:   slices.Clone(upgradableFrom),
		AcknowledgedFrom: acknowledged,
		AcknowledgeValue: DefaultAcknowledgeValue,
	}, true
}

// CheckRecorded reads the release recorded in contract.ReleaseConfigMap in
// namespace, and returns it with a *RefusedError when t can't replace it
// in place, by Check's rules: it passes for t.Release itself, a release t
// upgrades from, and t.AcknowledgedFrom, and refuses anything else, a
// newer release as a downgrade. Without a record, as on a fresh install, a
// migration from v1 or an upgrade from a release that kept none, it
// returns "" and nil. CheckRecorded never writes.
func CheckRecorded(ctx context.Context, r client.Reader, namespace string, t Target) (string, error) {
	cm := &corev1.ConfigMap{}
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: contract.ReleaseConfigMap}, cm)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get the ConfigMap %s/%s: %w", namespace, contract.ReleaseConfigMap, err)
	}
	recorded := cm.Data[contract.ReleaseKey]
	if recorded == "" {
		return "", nil
	}
	return recorded, refuse(t, []string{recorded})
}

// Record records release in contract.ReleaseConfigMap in namespace,
// creating the ConfigMap if it is missing. Call it only once
// CheckRecorded has allowed release to replace what it holds.
//
// A non-nil owner, the controller's Deployment, is added to the record's
// owners, so that the record goes with the installation: helm upgrade
// keeps the Deployment and so the record, and helm uninstall deletes the
// Deployment and the garbage collector the record, so that a fresh install
// in the same namespace, which an upgrade the record refuses calls for,
// starts without one.
func Record(ctx context.Context, c client.Client, namespace, release string, owner *metav1.OwnerReference) error {
	key := client.ObjectKey{Namespace: namespace, Name: contract.ReleaseConfigMap}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm := &corev1.ConfigMap{}
		err := c.Get(ctx, key, cm)
		if apierrors.IsNotFound(err) {
			cm = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: contract.ReleaseConfigMap},
				Data:       map[string]string{contract.ReleaseKey: release},
			}
			if owner != nil {
				cm.OwnerReferences = []metav1.OwnerReference{*owner}
			}
			err = c.Create(ctx, cm)
			if apierrors.IsAlreadyExists(err) {
				// Another replica created it: read it again.
				return apierrors.NewConflict(corev1.Resource("configmaps"), key.Name, err)
			}
			return err
		}
		if err != nil {
			return err
		}
		owned := owner == nil || slices.ContainsFunc(cm.OwnerReferences, func(o metav1.OwnerReference) bool {
			return o.UID == owner.UID
		})
		if cm.Data[contract.ReleaseKey] == release && owned {
			return nil
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[contract.ReleaseKey] = release
		if !owned {
			cm.OwnerReferences = append(cm.OwnerReferences, *owner)
		}
		return c.Update(ctx, cm)
	})
	if err != nil {
		return fmt.Errorf("record the release %s in the ConfigMap %s/%s: %w", release, namespace, contract.ReleaseConfigMap, err)
	}
	return nil
}

// RecordOwner returns the owner reference Record adds for the Deployment
// named name in namespace, the controller's, or nil when there is none,
// as when the controller runs out of the cluster.
func RecordOwner(ctx context.Context, r client.Reader, namespace, name string) (*metav1.OwnerReference, error) {
	d := &metav1.PartialObjectMetadata{}
	d.SetGroupVersionKind(appsv1.SchemeGroupVersion.WithKind("Deployment"))
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, d)
	if apierrors.IsNotFound(err) {
		return nil, nil //nolint:nilnil // no Deployment, no owner.
	}
	if err != nil {
		return nil, fmt.Errorf("get the Deployment %s/%s: %w", namespace, name, err)
	}
	return &metav1.OwnerReference{
		APIVersion: appsv1.SchemeGroupVersion.String(),
		Kind:       "Deployment",
		Name:       d.GetName(),
		UID:        d.GetUID(),
	}, nil
}
