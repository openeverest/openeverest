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

package kubernetes

import (
	"context"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// The calls below verify a plugin workload's identity (spec 005 §4.12).
// They go to the API server, never to a cache: an identity must be checked
// against the objects as they are now, and the server is granted only get
// on ServiceAccounts, which a cache could not list and watch.

// ReviewToken asks the API server whether token authenticates for one of
// audiences (a TokenReview) and returns its answer.
func (k *Kubernetes) ReviewToken(ctx context.Context, token string, audiences []string) (*authenticationv1.TokenReviewStatus, error) {
	review := &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: audiences},
	}
	if err := k.directClient().Create(ctx, review); err != nil {
		return nil, err
	}
	return &review.Status, nil
}

// GetServiceAccount returns a ServiceAccount, read from the API server.
func (k *Kubernetes) GetServiceAccount(ctx context.Context, key ctrlclient.ObjectKey) (*corev1.ServiceAccount, error) {
	sa := &corev1.ServiceAccount{}
	if err := k.directClient().Get(ctx, key, sa); err != nil {
		return nil, err
	}
	return sa, nil
}

// GetPod returns a pod, read from the API server.
func (k *Kubernetes) GetPod(ctx context.Context, key ctrlclient.ObjectKey) (*corev1.Pod, error) {
	pod := &corev1.Pod{}
	if err := k.directClient().Get(ctx, key, pod); err != nil {
		return nil, err
	}
	return pod, nil
}

// directClient returns a client that reads from the API server: the watch
// client, which is always built without a cache, or the client a test
// connector was given.
//
//nolint:ireturn // the client is chosen at run time
func (k *Kubernetes) directClient() ctrlclient.Client {
	if k.watchClient != nil {
		return k.watchClient
	}
	return k.k8sClient
}
