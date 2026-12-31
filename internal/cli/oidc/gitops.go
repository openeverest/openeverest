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

package oidc

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// FlagPrintValues is the name of the flag that prints the Helm values
// instead of writing to the cluster.
const FlagPrintValues = "print-values"

// chartLabel is the label the core chart sets on every object it renders.
const chartLabel = "helm.sh/chart"

// valuesAdvice ends the errors of CheckManaged.
const valuesAdvice = "Set server.oidc in the chart's values instead: " +
	"'openeverest settings oidc configure --" + FlagPrintValues + "' prints them for the same flags."

// ManagedError says that settings oidc configure would write what a GitOps
// controller or the chart puts back, so it stopped.
type ManagedError struct {
	// Object is what is managed, such as "ConfigMap openeverest-settings".
	Object string
	// GitOps is the controller that applies Object, nil when the chart
	// renders Object from its values.
	GitOps *gitops.Controller
}

func (e *ManagedError) Error() string {
	if e.GitOps == nil {
		return fmt.Sprintf("The chart renders %s from the Helm value server.oidc, so the next upgrade would put the values back. %s",
			e.Object, valuesAdvice)
	}
	return fmt.Sprintf("%s is applied by %s, which would revert a change made in the cluster. %s", e.Object, e.GitOps, valuesAdvice)
}

// CheckManaged returns a *ManagedError when the settings ConfigMap of k's
// namespace is rendered by the chart from server.oidc, or when it or the
// API server's Deployment carries a mark only a GitOps controller sets
// (gitops.Marked): the command would write what the chart or the
// controller puts back. When one of them only has the label Argo CD
// tracks by default, which other tools set too (gitops.TrackingLabel),
// it writes a warning to w and returns nil.
func CheckManaged(ctx context.Context, k kubernetes.KubernetesConnector, w io.Writer) error {
	type object struct {
		name string
		meta metav1.Object
	}
	var objects []object

	settings := "ConfigMap " + common.EverestSettingsConfigMapName
	cm, err := k.GetConfigMap(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: common.EverestSettingsConfigMapName})
	switch {
	case k8serrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("read %s: %w", settings, err)
	case cm.GetLabels()[chartLabel] != "":
		return &ManagedError{Object: settings}
	default:
		objects = append(objects, object{settings, cm})
	}

	server := "Deployment " + common.PerconaEverestDeploymentName
	d, err := k.GetDeployment(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: common.PerconaEverestDeploymentName})
	switch {
	case k8serrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("read %s: %w", server, err)
	default:
		objects = append(objects, object{server, d})
	}

	for _, o := range objects {
		if g := gitops.Marked(o.meta); g != nil {
			return &ManagedError{Object: o.name, GitOps: g}
		}
	}
	for _, o := range objects {
		if label := gitops.TrackingLabel(o.meta); label != "" {
			fmt.Fprintf(w, "Warning: %s has the label %s and isn't from a Helm release: Argo CD tracks what it applies "+
				"with this label by default, so a GitOps tool may manage it and revert this change. If one does, set "+
				"server.oidc in the chart's values instead: 'openeverest settings oidc configure --%s' prints them for "+
				"the same flags.\n", o.name, label, FlagPrintValues)
			return nil
		}
	}
	return nil
}

// Values returns the Helm values of the core chart that configure what
// cfg does: server.oidc.
func Values(cfg Config) ([]byte, error) {
	values := struct {
		Server struct {
			OIDC common.OIDCConfig `yaml:"oidc"`
		} `yaml:"server"`
	}{}
	values.Server.OIDC = common.OIDCConfig{IssuerURL: cfg.IssuerURL, ClientID: cfg.ClientID, Scopes: cfg.Scopes}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2) //nolint:mnd // the indent of the chart's values.yaml
	if err := enc.Encode(values); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
