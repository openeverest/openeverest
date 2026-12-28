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
	"errors"
	"fmt"

	"go.uber.org/zap"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// coreStampCRD is the CRD on which core's controller stamps the namespace
// it runs in. Every authenticated identity can get it.
const coreStampCRD = "instances.core.openeverest.io"

// NewForCore returns a connector to the namespace OpenEverest core runs in,
// which core's controller stamps on its CRDs. Unlike a Helm release, the
// stamp is there however core was installed, Argo CD included, and reading
// it needs no access to other namespaces.
func NewForCore(ctx context.Context, kubeconfigPath string, l *zap.SugaredLogger) (KubernetesConnector, error) {
	k, err := newFromKubeconfig(kubeconfigPath, l, "")
	if err != nil {
		return nil, err
	}
	if k.namespace, err = coreNamespace(ctx, k.k8sClient); err != nil {
		return nil, err
	}
	return k, nil
}

// coreNamespace returns the namespace core's controller stamps on
// coreStampCRD.
func coreNamespace(ctx context.Context, c ctrlclient.Reader) (string, error) {
	crd := &metav1.PartialObjectMetadata{}
	crd.SetGroupVersionKind(apiextv1.SchemeGroupVersion.WithKind("CustomResourceDefinition"))
	if err := c.Get(ctx, ctrlclient.ObjectKey{Name: coreStampCRD}, crd); err != nil {
		if k8serrors.IsNotFound(err) {
			return "", errors.New("OpenEverest is not installed: the cluster has no " + coreStampCRD + " CRD")
		}
		return "", fmt.Errorf("find the namespace OpenEverest runs in: get the %s CRD: %w", coreStampCRD, err)
	}
	namespace := crd.GetAnnotations()[contract.SystemNamespaceAnnotation]
	if namespace == "" {
		return "", fmt.Errorf("the %s CRD does not carry the namespace OpenEverest runs in (%s): "+
			"its controller writes it at startup; is the controller running?",
			coreStampCRD, contract.SystemNamespaceAnnotation)
	}
	return namespace, nil
}
