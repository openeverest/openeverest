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

package helm

import (
	"helm.sh/helm/v3/pkg/action"

	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// valueFalse is the string representation of a disabled Helm chart value.
const valueFalse = "false"

// Values contains the different values that can be set in the Helm chart.
type Values struct {
	ClusterType        kubernetes.ClusterType
	VersionMetadataURL string
	DisableTelemetry   bool
}

// NewValues creates a map of values that can be used to render the Helm chart.
func NewValues(v Values) map[string]string {
	values := make(map[string]string)
	// the CLI does the preflight checks already,
	// no need to re-run them during the upgrade.
	values["upgrade.preflightChecks"] = valueFalse

	// No need to deploy the default DB namespace with the helm chart.
	// We will create it separately so that we're able to provide its
	// details as a separate step and also to avoid any potential issues.
	values["dbNamespace.enabled"] = valueFalse

	if v.ClusterType == kubernetes.ClusterTypeOpenShift {
		values["compatibility.openshift"] = "true"
		values["olm.install"] = valueFalse
		values["kube-state-metrics.rbac.create"] = valueFalse
		values["kube-state-metrics.securityContext.enabled"] = valueFalse
	}
	if v.VersionMetadataURL != "" {
		values["versionMetadataURL"] = v.VersionMetadataURL
	}
	if v.DisableTelemetry {
		values["telemetry"] = valueFalse
	}
	return values
}

// TelemetryDisabled reports whether the user-supplied values of a release turn
// telemetry off, in either form the chart accepts: telemetry=false or
// telemetry.enabled=false.
func TelemetryDisabled(values map[string]any) bool {
	switch t := values["telemetry"].(type) {
	case bool:
		return !t
	case map[string]any:
		enabled, ok := t["enabled"].(bool)
		return ok && !enabled
	default:
		return false
	}
}

// ReleaseValues returns the values the user supplied to a release.
func ReleaseValues(kubeconfigPath, namespace, releaseName string) (map[string]any, error) {
	cfg, err := newActionsCfg(namespace, kubeconfigPath)
	if err != nil {
		return nil, err
	}
	return action.NewGetValues(cfg).Run(releaseName)
}
