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

// Package secretcache bounds the Secrets the controller's cache holds to
// those OpenEverest defines, and reads any other Secret from the API server.
//
// The cache holds a Secret when it carries openeverest.io/definition, as
// every Secret the HTTP API writes does, and as the credentials Secrets and
// CA bundles applied another way should. Without that filter it
// would hold every Secret of the cluster, Helm releases and service account
// tokens included, and the controller's memory would grow with them until
// it ran out.
//
// An object may still reference a Secret without the label, such as a CA
// bundle cert-manager writes. Reader reads such a Secret from the API
// server; since no event of the cache follows its changes, the reconciler
// that read it reads it again after Resync.
package secretcache

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/common"
)

// Resync is how long a reconciler that read a Secret the cache does not hold
// waits before it reads the Secret again.
const Resync = time.Minute

// Selector selects the Secrets the cache holds: those that carry
// openeverest.io/definition.
func Selector() labels.Selector { //nolint:ireturn // the cache options take the interface
	req, err := labels.NewRequirement(common.OpenEverestDefinitionLabel, selection.Exists, nil)
	if err != nil {
		// The label key is a constant that is valid.
		panic(err)
	}
	return labels.NewSelector().Add(*req)
}

// Holds reports whether the cache holds a Secret with these labels.
func Holds(secretLabels map[string]string) bool {
	return Selector().Matches(labels.Set(secretLabels))
}

// Reader reads Secrets from Cache, and from APIReader those Cache does not
// hold, for one reconcile. Use a new one for each.
type Reader struct {
	// Cache is the manager's client, which reads from its cache.
	Cache client.Reader
	// APIReader reads from the API server.
	APIReader client.Reader

	uncached bool
}

// Get reads the Secret named key into secret: from the cache, and from the
// API server when the cache does not hold it.
func (r *Reader) Get(ctx context.Context, key types.NamespacedName, secret *corev1.Secret) error {
	err := r.Cache.Get(ctx, key, secret)
	if !apierrors.IsNotFound(err) {
		return err
	}
	// A Secret the cache does not hold may exist without the label, or be
	// created without it: no event would say so.
	r.uncached = true
	return r.APIReader.Get(ctx, key, secret)
}

// Result returns the result of a reconcile that succeeded: when it read a
// Secret the cache does not hold, a requeue after Resync.
func (r *Reader) Result() ctrl.Result {
	if r.uncached {
		return ctrl.Result{RequeueAfter: Resync}
	}
	return ctrl.Result{}
}
