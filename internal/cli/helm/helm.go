// everest
// Copyright (C) 2023 Percona LLC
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

// Package helm finds the namespace OpenEverest is installed in from its
// Helm release.
package helm

import (
	"os"
	"strings"

	"helm.sh/helm/v3/pkg/action"
	"k8s.io/cli-runtime/pkg/genericclioptions"
)

// EverestChartName is the name of the OpenEverest Helm chart.
const EverestChartName = "openeverest"

func newActionsCfg(namespace, kubeconfig string) (*action.Configuration, error) {
	logger := func(_ string, _ ...any) {}
	cfg := action.Configuration{}
	restClientGetter := genericclioptions.ConfigFlags{
		Namespace: &namespace,
	}
	if kubeconfig != "" {
		home := os.Getenv("HOME")
		kubeconfig = strings.ReplaceAll(kubeconfig, "~", home)
		restClientGetter.KubeConfig = &kubeconfig
	}
	if err := cfg.Init(&restClientGetter, namespace, "", logger); err != nil {
		return nil, err
	}
	cfg.Releases.MaxHistory = 3
	return &cfg, nil
}
