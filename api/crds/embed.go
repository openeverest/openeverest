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

// Package crds embeds the CustomResourceDefinitions controller-gen writes
// here, for code that needs the schema the API server enforces, such as the
// schema class validations type self with.
package crds

import "embed"

// CRDs holds every CustomResourceDefinition, one file per resource, named
// <group>_<plural>.yaml.
//
//go:embed *.openeverest.io_*.yaml
var CRDs embed.FS
