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

// Package openeverest embeds the openeverest Helm chart, for the dev installs
// of everestctl. .helmignore keeps this file out of the chart.
package openeverest

import "embed"

// Chart holds the files of the chart that a dev install needs: not the
// dependencies `helm dependency build` downloads into charts/, nor crds/,
// whose links embed.FS can't hold (the Makefile's link-crds recreates them).
//
//go:embed Chart.yaml Chart.lock values.yaml .helmignore Makefile
//go:embed all:templates all:charts/openeverest-crds
//go:embed charts/pmm3/Chart.yaml charts/pmm3/Chart.lock charts/pmm3/values.yaml
var Chart embed.FS
