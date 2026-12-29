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

package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSetHelmRelease(t *testing.T) {
	t.Parallel()

	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: EverestRBACConfigMapName, Namespace: "oe", Labels: map[string]string{"a": "b"},
	}}
	SetHelmRelease(cm, "openeverest")
	assert.Equal(t, map[string]string{"a": "b", "app.kubernetes.io/managed-by": "Helm"}, cm.Labels)
	assert.Equal(t, map[string]string{
		"meta.helm.sh/release-name": "openeverest", "meta.helm.sh/release-namespace": "oe",
	}, cm.Annotations)

	bare := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: EverestJWTSecretName, Namespace: "oe"}}
	SetHelmRelease(bare, "")
	assert.Nil(t, bare.Labels, "no release, no metadata")
	assert.Nil(t, bare.Annotations, "no release, no metadata")
}
