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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
)

// The signal that a cluster runs OpenEverest v1: its operator's Deployment
// in its system namespace, where v1's chart always installs it. The
// migration's switch deletes it before it installs v2. The core chart's
// render-time guard (charts/openeverest/templates/_v1-check.tpl) names the
// same objects; a test keeps the two equal.
const (
	// V1OperatorDeployment is the name of v1's operator Deployment.
	V1OperatorDeployment = common.PerconaEverestOperatorDeploymentName
	// V1SystemNamespace is the namespace v1 runs in.
	V1SystemNamespace = common.V1SystemNamespace
)

// MigrationDocsURL is the page that explains how to move v1 to v2.
const MigrationDocsURL = "https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/"

// v1MessageFormat is the message of V1Error, formatted with
// V1OperatorDeployment, V1SystemNamespace and MigrationDocsURL. The core
// chart's render-time guard fails with the same format.
const v1MessageFormat = "OpenEverest v1 runs in this cluster: the Deployment %s is in the Namespace %s. " +
	"OpenEverest 2 can't be installed next to it, nor over it with helm upgrade: " +
	"only openeverest-v1-to-v2 moves an installation from v1 to v2. See %s"

// V1Error is the error CheckV1 returns when the cluster runs OpenEverest
// v1. Its message is the one the core chart fails its render with.
type V1Error struct{}

func (*V1Error) Error() string {
	return fmt.Sprintf(v1MessageFormat, V1OperatorDeployment, V1SystemNamespace, MigrationDocsURL)
}

// CheckV1 returns a *V1Error when the cluster runs OpenEverest v1: the
// Deployment V1OperatorDeployment exists in V1SystemNamespace, and that
// Namespace doesn't carry contract.SwitchedAnnotation. openeverest-v1-to-v2
// sets the annotation before it installs v2 and its rollback removes it, so
// a migration passes whatever v1 objects it has left at that point.
//
// A read the caller may not make fails the check with an error that is not
// a *V1Error: the check fails closed, so that missing RBAC can't let core
// start next to v1. CheckV1 never writes.
func CheckV1(ctx context.Context, r client.Reader) error {
	deployment := &metav1.PartialObjectMetadata{}
	deployment.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	err := r.Get(ctx, client.ObjectKey{Namespace: V1SystemNamespace, Name: V1OperatorDeployment}, deployment)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check whether OpenEverest v1 runs in this cluster: get the Deployment %s/%s: %w",
			V1SystemNamespace, V1OperatorDeployment, err)
	}
	ns := &metav1.PartialObjectMetadata{}
	ns.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: "Namespace"})
	if err := r.Get(ctx, client.ObjectKey{Name: V1SystemNamespace}, ns); err != nil {
		// The Deployment was just there: a Namespace gone since is being
		// deleted, and v1 with it, but core can't tell yet.
		return fmt.Errorf("check whether OpenEverest v1 runs in this cluster: get the Namespace %s: %w",
			V1SystemNamespace, err)
	}
	if _, switched := ns.GetAnnotations()[contract.SwitchedAnnotation]; switched {
		return nil
	}
	return &V1Error{}
}
