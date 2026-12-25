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

package ledger

import (
	"context"
	"fmt"

	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
)

// ServerTLSSecret returns the Secret v1's server serves HTTPS with, from
// the values of the main v1 release: "" when it serves plain HTTP.
func ServerTLSSecret(ctx context.Context, c client.Reader, releases *helmx.V1Releases) (string, error) {
	if releases == nil {
		return "", nil
	}
	ref := releases.Main.Secret
	var s corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, &s); err != nil {
		return "", fmt.Errorf("get the record of the v1 release: %w", err)
	}
	rel, err := helmx.ReleaseFromRecord(&s)
	if err != nil {
		return "", err
	}
	vals := rel.Config
	if rel.Chart != nil {
		if vals, err = chartutil.CoalesceValues(rel.Chart, rel.Config); err != nil {
			return "", fmt.Errorf("read the values of the v1 release: %w", err)
		}
	}
	if enabled, _, _ := unstructured.NestedBool(vals, "server", "tls", "enabled"); !enabled {
		return "", nil
	}
	if name, _, _ := unstructured.NestedString(vals, "server", "tls", "secret", "name"); name != "" {
		return name, nil
	}
	return platform.DefaultServerTLSSecretName, nil
}
