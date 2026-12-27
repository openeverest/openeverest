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

package handlers

import (
	"errors"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

// ClusterNotFoundError is the error for a request naming a cluster this
// server does not serve. It is a Kubernetes NotFound for the clusters
// resource, so the API answers 404, and it is told apart from an object that
// is not found with IsClusterNotFound.
type ClusterNotFoundError struct {
	*k8serrors.StatusError
}

// Unwrap returns the Kubernetes NotFound the error carries.
func (e *ClusterNotFoundError) Unwrap() error {
	return e.StatusError
}

// NewClusterNotFound returns the error for the cluster name, which this
// server does not serve.
func NewClusterNotFound(name string) error {
	return &ClusterNotFoundError{
		StatusError: k8serrors.NewNotFound(schema.GroupResource{Resource: "clusters"}, name),
	}
}

// IsClusterNotFound reports whether err, or an error it wraps, is one
// NewClusterNotFound returned.
func IsClusterNotFound(err error) bool {
	var target *ClusterNotFoundError
	return errors.As(err, &target)
}

// NewPluginContext returns the plugin context of user, who can access
// namespaces. A plugin backend calling with a delegated user token must not
// learn the user's groups: the token carries them sealed for that reason
// (spec 013 §4.8).
func NewPluginContext(user rbac.User, namespaces []string) *api.PluginContext {
	pc := &api.PluginContext{
		User:       user.Subject,
		Namespaces: namespaces,
	}
	if user.Kind != rbac.PrincipalDelegated {
		pc.Groups = user.Groups
	}
	return pc
}
