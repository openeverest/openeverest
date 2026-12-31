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

// Package validation provides the validation handler.
package validation

import (
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
)

type validateHandler struct {
	log           *zap.SugaredLogger
	next          handlers.Handler
	kubeConnector kubernetes.KubernetesConnector
}

// New returns a new RBAC handler.
//
//nolint:ireturn
func New(
	log *zap.SugaredLogger,
	kubeConnector kubernetes.KubernetesConnector,
) handlers.Handler {
	l := log.With("handler", "validator")
	return &validateHandler{
		log:           l,
		kubeConnector: kubeConnector,
	}
}

// SetNext sets the next handler to call in the chain.
func (h *validateHandler) SetNext(next handlers.Handler) {
	h.next = next
}

// readsCluster reports whether the checks that read the objects of cluster
// can run. kubeConnector reaches only the cluster the server runs in, so a
// request naming any other cluster skips them: they would read the wrong
// cluster's objects, and answer before RBAC does. The request goes on to
// RBAC, which answers 403 to a caller without a grant there, and then to the
// Kubernetes handler, which answers 404.
func readsCluster(cluster string) bool {
	return cluster == k8shandler.ServedClusterName
}
