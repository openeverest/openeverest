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

package validation

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	corev1 "k8s.io/api/core/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract/definitions"
	"github.com/openeverest/openeverest/v2/internal/common"
)

// CreateConfigMap validates and creates a ConfigMap.
func (h *validateHandler) CreateConfigMap(ctx context.Context, cluster, namespace string, configMap *corev1.ConfigMap) (*corev1.ConfigMap, error) {
	if configMap == nil {
		return nil, errors.Join(ErrInvalidRequest, errors.New("configmap cannot be nil"))
	}
	if err := validateConfigMapName(configMap.Name); err != nil {
		return nil, errors.Join(ErrInvalidRequest, fmt.Errorf("invalid ConfigMap name: %w", err))
	}

	definition := configMap.GetLabels()[common.OpenEverestDefinitionLabel]
	if definition == "" {
		return nil, errors.Join(ErrInvalidRequest, fmt.Errorf("missing %s label", common.OpenEverestDefinitionLabel))
	}

	providerName := configMap.GetLabels()[common.OpenEverestProviderLabel]
	if providerName == "" {
		return nil, errors.Join(ErrInvalidRequest, fmt.Errorf("missing %s label", common.OpenEverestProviderLabel))
	}

	if !readsCluster(cluster) {
		return h.next.CreateConfigMap(ctx, cluster, namespace, configMap)
	}

	// Fetch the provider for validation.
	provider, err := h.kubeConnector.GetProvider(ctx, ctrlclient.ObjectKey{Name: providerName})
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, fmt.Errorf("failed to get provider %q: %w", providerName, err))
	}

	// Validate configmap data against the schema.
	if err := definitions.ValidateConfigMapSchema(configMap, &provider.Spec); err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}

	return h.next.CreateConfigMap(ctx, cluster, namespace, configMap)
}

// ListConfigMaps proxies the request to the next handler.
func (h *validateHandler) ListConfigMaps(ctx context.Context, cluster, namespace, provider, definition string) (*corev1.ConfigMapList, error) {
	return h.next.ListConfigMaps(ctx, cluster, namespace, provider, definition)
}

// GetConfigMap proxies the request to the next handler.
func (h *validateHandler) GetConfigMap(ctx context.Context, cluster, namespace, name string) (*corev1.ConfigMap, error) {
	return h.next.GetConfigMap(ctx, cluster, namespace, name)
}

// DeleteConfigMap proxies the request to the next handler.
func (h *validateHandler) DeleteConfigMap(ctx context.Context, cluster, namespace, name string) error {
	// TODO: Check if configmap is in use by any instances before allowing deletion.
	return h.next.DeleteConfigMap(ctx, cluster, namespace, name)
}

// configMapNameRegexp matches an RFC 1035 label.
var configMapNameRegexp = regexp.MustCompile("^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$")

// maxConfigMapNameLength is the longest name a ConfigMap created through the
// API may have.
const maxConfigMapNameLength = 22

// validateConfigMapName checks that name is an RFC 1035 label of at most
// maxConfigMapNameLength characters.
func validateConfigMapName(name string) error {
	if len(name) > maxConfigMapNameLength {
		return fmt.Errorf("'name' can be at most %d characters long", maxConfigMapNameLength)
	}
	if !configMapNameRegexp.MatchString(name) {
		return errors.New("'name' is not RFC 1035 compatible. The name should contain only lowercase alphanumeric characters or '-', start with an alphabetic character, end with an alphanumeric character")
	}
	return nil
}
