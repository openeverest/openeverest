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

package k8s

import (
	"context"
	"path"
	"strings"

	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// ListPlugins returns the enabled plugins advertised to the frontend loader.
// The cluster also shapes the asset URLs the descriptors point back to.
func (h *k8sHandler) ListPlugins(ctx context.Context, cluster string) (api.PluginDescriptorList, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	plugins, err := kc.ListPlugins(ctx)
	if err != nil {
		return nil, err
	}

	descriptors := make(api.PluginDescriptorList, 0, len(plugins.Items))
	for _, p := range plugins.Items {
		// A name that is not canonical was stored before the CRD refused
		// it; the plugin proxy does not serve it, so it is not listed.
		if !p.Spec.IsEnabled() || !extensionsv1alpha1.IsValidPluginName(p.Name) {
			continue
		}
		var extPoints []api.PluginExtensionPoint
		if p.Spec.Frontend != nil {
			for _, ep := range p.Spec.Frontend.ExtensionPoints {
				extPoints = append(extPoints, api.PluginExtensionPoint{
					Type:      ep.Type,
					Label:     ep.Label,
					Path:      ep.Path,
					Icon:      ResolvePluginAssetPath(cluster, p.Name, ep.Icon),
					Providers: ep.Providers,
				})
			}
		}
		descriptors = append(descriptors, api.PluginDescriptor{
			Name:                         p.Name,
			DisplayName:                  p.Spec.DisplayName,
			Description:                  p.Spec.Description,
			Version:                      p.Spec.Version,
			Vendor:                       p.Spec.Vendor,
			Icon:                         ResolvePluginAssetPath(cluster, p.Name, p.Spec.Icon),
			CompatibleHostVersions:       p.Spec.CompatibleHostVersions,
			CompatibleUiContractVersions: p.Spec.CompatibleUIContractVersions,
			BundleUrl:                    PluginBundleURL(cluster, &p),
			ExtensionPoints:              extPoints,
		})
	}
	return descriptors, nil
}

// GetPluginContext returns the calling user's identity and the namespaces they
// can access in the cluster. Plugins use it to scope their queries per tenant.
func (h *k8sHandler) GetPluginContext(ctx context.Context, cluster string) (*api.PluginContext, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	user, err := rbac.GetUser(ctx)
	if err != nil {
		return nil, err
	}

	nsList, err := kc.GetDBNamespaces(ctx)
	if err != nil {
		return nil, err
	}
	namespaces := make([]string, 0, len(nsList.Items))
	for _, ns := range nsList.Items {
		namespaces = append(namespaces, ns.Name)
	}

	return handlers.NewPluginContext(user, namespaces), nil
}

// PluginBundleURL returns the URL the UI imports a plugin's frontend bundle
// from. The plugin proxy serves exactly this URL, and the plugin's icons,
// without authentication, so it must agree with what ListPlugins advertises.
func PluginBundleURL(cluster string, p *extensionsv1alpha1.Plugin) string {
	bundlePath := defaultPluginBundlePath
	if p.Spec.Frontend != nil && p.Spec.Frontend.BundlePath != "" {
		bundlePath = p.Spec.Frontend.BundlePath
	}
	return path.Join(PluginBasePath(cluster, p.Name), bundlePath)
}

// defaultPluginBundlePath matches the Plugin CRD default for bundlePath.
const defaultPluginBundlePath = "/main.js"

// PluginBasePath returns the proxy base a plugin's paths are served under.
func PluginBasePath(cluster, name string) string {
	return path.Join("/v1/clusters", cluster, "plugins", name)
}

// ResolvePluginAssetPath resolves a relative asset path (e.g. "icon.png") to the
// full plugin proxy URL. Absolute URLs, data URIs, and already-resolved /v1/
// paths are returned unchanged. Empty strings are returned as-is.
func ResolvePluginAssetPath(cluster, pluginName, assetPath string) string {
	if assetPath == "" {
		return ""
	}
	if strings.HasPrefix(assetPath, "http://") ||
		strings.HasPrefix(assetPath, "https://") ||
		strings.HasPrefix(assetPath, "data:") ||
		strings.HasPrefix(assetPath, PluginBasePath(cluster, pluginName)+"/") {
		return assetPath
	}
	return path.Join(PluginBasePath(cluster, pluginName), assetPath)
}
