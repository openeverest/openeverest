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

package providers

import (
	"github.com/blang/semver/v4"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Minimums are the smallest engine a provider release admits: its CPU and
// memory limits, which it then requires, and its storage. A zero value has
// no minimum.
type Minimums struct {
	CPU     resource.Quantity
	Memory  resource.Quantity
	Storage resource.Quantity
}

// minimumsSince are the minimums of the releases of a provider from Since
// on, until the next entry.
type minimumsSince struct {
	Minimums

	Since string
}

// minimumsOf returns the minimums each provider's admission enforces on the
// engine of an Instance, oldest release first. They live in the providers'
// code, so the tool carries them.
//
// The PSMDB provider requires CPU and memory limits of at least 600m and
// 512Mi and storage of at least 1Gi in every release from 0.2.0 to 0.6.1
// (internal/provider/validate.go). From 0.6.2 on, it admits the 512M of
// memory and 1G of storage v1 accepted
// (provider-percona-server-mongodb#188). The PXC and PostgreSQL providers
// enforce no minimums.
func minimumsOf(e Extension) []minimumsSince {
	if e != PSMDB {
		return nil
	}
	return []minimumsSince{
		{
			Since: "0.0.0",
			Minimums: Minimums{
				CPU:     resource.MustParse("600m"),
				Memory:  resource.MustParse("512Mi"),
				Storage: resource.MustParse("1Gi"),
			},
		},
		{
			Since: "0.6.2",
			Minimums: Minimums{
				CPU:     resource.MustParse("600m"),
				Memory:  resource.MustParse("512M"),
				Storage: resource.MustParse("1G"),
			},
		},
	}
}

// ResourceMinimums returns the minimums release version of e's provider
// enforces on the engine, and false when it enforces none.
func ResourceMinimums(e Extension, version string) (Minimums, bool) {
	v, err := semver.Parse(version)
	if err != nil {
		return Minimums{}, false
	}
	var out *Minimums
	for _, m := range minimumsOf(e) {
		if since, err := semver.Parse(m.Since); err == nil && v.GTE(since) {
			out = &m.Minimums
		}
	}
	if out == nil {
		return Minimums{}, false
	}
	return *out, true
}
