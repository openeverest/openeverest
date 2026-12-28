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

const (
	// FlagChartDir is a CLI flag for specifying the chart directory.
	FlagChartDir = "chart-dir"
	// FlagRepository is a CLI flag for specifying the Helm repository.
	FlagRepository = "helm.repository"
	// FlagHelmSet is a CLI flag for setting Helm values.
	FlagHelmSet = "helm.set"
	// FlagHelmValues is a CLI flag for specifying Helm values files.
	FlagHelmValues = "helm.values"
	// FlagHelmReuseValues is a CLI flag for reusing Helm values.
	FlagHelmReuseValues = "helm.reuse-values"
	// FlagHelmResetValues is a CLI flag for resetting Helm values.
	FlagHelmResetValues = "helm.reset-values"
	// FlagHelmResetThenReuseValues is a CLI flag for resetting then reusing Helm values.
	FlagHelmResetThenReuseValues = "helm.reset-then-reuse-values"
)
