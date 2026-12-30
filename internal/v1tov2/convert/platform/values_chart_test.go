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

package platform

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// v1's chart rendered the server's certificate from server.tls.secret.certs
// into an untyped (Opaque) Secret. A migrated install keeps that Secret, as
// switch hands it over: v2's chart, given the values CoreValues makes of
// v1's, must accept them, render no Secret over it (its type is
// immutable), and serve from it by its v1 name.
func TestCoreValues_V1CertificateStaysInItsSecret(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, secret string
		tls          map[string]any
	}{
		{name: "v1's default name", secret: names.DefaultServerTLSSecret, tls: map[string]any{}},
		{name: "named in v1's values", secret: "my-tls", tls: map[string]any{"name": "my-tls"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.tls["certs"] = map[string]any{"tls.crt": "CRT", "tls.key": "KEY"}
			values, dropped := CoreValues(map[string]any{
				"server": map[string]any{"tls": map[string]any{"enabled": true, "secret": tc.tls}},
			})
			assert.Contains(t, dropped, "server.tls.secret.certs.tls.key")
			name, _ := lookupValue(values, []string{keyServer, "tls", "secret", "name"})
			assert.Equal(t, tc.secret, name)

			files := renderCore(t, values)
			var deployment *appsv1.Deployment
			for file, manifest := range files {
				for doc := range strings.SplitSeq(manifest, "\n---") {
					var head struct {
						Kind     string `json:"kind"`
						Metadata struct {
							Name string `json:"name"`
						} `json:"metadata"`
					}
					require.NoError(t, yaml.Unmarshal([]byte(doc), &head), file)
					assert.False(t, head.Kind == "Secret" && head.Metadata.Name == tc.secret,
						"%s renders the Secret %s over the one switch hands over", file, tc.secret)
					if head.Kind == "Deployment" && head.Metadata.Name == "openeverest-server" {
						deployment = &appsv1.Deployment{}
						require.NoError(t, yaml.Unmarshal([]byte(doc), deployment))
					}
				}
			}
			require.NotNil(t, deployment, "the server's Deployment")
			var mounted string
			for _, v := range deployment.Spec.Template.Spec.Volumes {
				if v.Secret != nil && v.Name == "tls-certs" {
					mounted = v.Secret.SecretName
				}
			}
			assert.Equal(t, tc.secret, mounted, "the server mounts the kept Secret")
			assert.Contains(t, deployment.Spec.Template.Spec.Containers[0].Env,
				corev1.EnvVar{Name: "TLS_SECRET_NAME", Value: tc.secret},
				"and reads it when the mount is empty, without creating another",
			)
		})
	}
}

// renderCore renders the core chart in v1's system namespace with values,
// validated against its schema, and returns its own templates' output.
func renderCore(t *testing.T, values map[string]any) map[string]string {
	t.Helper()
	ch, err := loader.Load("../../../../charts/openeverest")
	require.NoError(t, err)
	// The subcharts are other charts' business, and helm dependency build
	// may not have fetched them.
	ch.SetDependencies()
	ch.Metadata.Dependencies = nil
	rv, err := chartutil.ToRenderValues(ch, values,
		chartutil.ReleaseOptions{Name: "openeverest", Namespace: SystemNamespace, Revision: 1, IsInstall: true},
		chartutil.DefaultCapabilities,
	)
	require.NoError(t, err, "the chart accepts the values")
	files, err := engine.Render(ch, rv)
	require.NoError(t, err)
	out := make(map[string]string)
	for name, manifest := range files {
		if strings.HasPrefix(name, "openeverest/templates/") && strings.HasSuffix(name, ".yaml") {
			out[name] = manifest
		}
	}
	return out
}
