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
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/controller/secretcache"
)

// TestCacheHoldsOnlyTheSecretsOpenEverestDefines runs the manager's cache
// options against a real API server, since a label selector is applied by
// the API server's list and watch: the cache must hold the labelled
// Secrets, and none of the others, Helm releases and service account
// tokens included. It is skipped unless KUBEBUILDER_ASSETS is set, as make
// test does.
func TestCacheHoldsOnlyTheSecretsOpenEverestDefines(t *testing.T) {
	t.Parallel()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: run make test")
	}
	env := &envtest.Environment{}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { _ = env.Stop() })
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	ctx := t.Context()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openeverest-system"}}
	require.NoError(t, c.Create(ctx, ns))
	secret := func(name string, typ corev1.SecretType, labels map[string]string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns.Name, Labels: labels},
			Type:       typ,
			Data:       map[string][]byte{"key": []byte("value")},
		}
	}
	for _, s := range []*corev1.Secret{
		secret("pmm-token", corev1.SecretTypeOpaque, map[string]string{
			common.OpenEverestDefinitionLabel: "ServiceAccountToken", common.OpenEverestMonitoringClassLabel: "pmm",
		}),
		secret("corp-ca", corev1.SecretTypeOpaque, map[string]string{
			common.OpenEverestDefinitionLabel: common.OpenEverestCABundleDefinition,
		}),
		secret("sh.helm.release.v1.openeverest.v1", "helm.sh/release.v1", map[string]string{"owner": "helm"}),
		secret("cert-manager-ca", corev1.SecretTypeOpaque, nil),
	} {
		require.NoError(t, c.Create(ctx, s))
	}

	opts := cacheOptions(ns.Name)
	opts.Scheme = scheme
	informers, err := cache.New(cfg, opts)
	require.NoError(t, err)
	cacheCtx, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	go func() { _ = informers.Start(cacheCtx) }()
	require.True(t, informers.WaitForCacheSync(ctx))

	cachedNames := func(tt require.TestingT) []string {
		list := &corev1.SecretList{}
		require.NoError(tt, informers.List(ctx, list))
		names := make([]string, 0, len(list.Items))
		for _, s := range list.Items {
			names = append(names, s.Name)
		}
		slices.Sort(names)
		return names
	}
	// The first List starts the Secret informer and waits for it to sync.
	assert.Equal(t, []string{"corp-ca", "pmm-token"}, cachedNames(t))
	err = informers.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "cert-manager-ca"}, &corev1.Secret{})
	assert.True(t, apierrors.IsNotFound(err), "an unlabelled Secret is not in the cache: %v", err)

	// The controllers read it from the API server instead.
	reader := &secretcache.Reader{Cache: informers, APIReader: c}
	got := &corev1.Secret{}
	require.NoError(t, reader.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "cert-manager-ca"}, got))
	assert.Equal(t, []byte("value"), got.Data["key"])

	// A Secret that loses the label leaves the cache, and one that gains it
	// joins.
	ca := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "corp-ca"}, ca))
	ca.Labels = nil
	require.NoError(t, c.Update(ctx, ca))
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "cert-manager-ca"}, got))
	got.Labels = map[string]string{common.OpenEverestDefinitionLabel: common.OpenEverestCABundleDefinition}
	require.NoError(t, c.Update(ctx, got))
	assert.EventuallyWithT(t, func(ct *assert.CollectT) {
		assert.Equal(ct, []string{"cert-manager-ca", "pmm-token"}, cachedNames(ct))
	},
		10*time.Second, 50*time.Millisecond,
	)
}
