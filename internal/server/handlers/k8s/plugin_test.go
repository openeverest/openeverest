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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

type pluginListConnector struct {
	kubernetes.KubernetesConnector
}

func (pluginListConnector) ListPlugins(_ context.Context, _ ...ctrlclient.ListOption) (*pluginv1alpha1.PluginList, error) {
	return &pluginv1alpha1.PluginList{Items: []pluginv1alpha1.Plugin{{
		ObjectMeta: metav1.ObjectMeta{Name: "demo"},
		Spec: pluginv1alpha1.PluginSpec{
			Enabled:  true,
			Frontend: &pluginv1alpha1.PluginFrontend{BundlePath: "/nested/custom.js"},
		},
	}}}, nil
}

func TestListPluginsUsesPublicBundleURL(t *testing.T) {
	t.Parallel()
	h := &k8sHandler{kubeConnector: pluginListConnector{}}
	plugins, err := h.ListPlugins(context.Background(), "prod")
	require.NoError(t, err)
	require.Len(t, plugins, 1)
	assert.Equal(t, "/v1/clusters/prod/plugins/demo/assets/bundle.js", plugins[0].BundleUrl)
}
