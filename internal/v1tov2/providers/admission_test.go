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

package providers_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

func TestAdmit(t *testing.T) {
	t.Parallel()

	q := func(s string) *resource.Quantity {
		v := resource.MustParse(s)
		return &v
	}
	n := func(i int32) *int32 { return &i }
	// ok is a database every release of the PSMDB provider admits.
	ok := func() providers.Shape {
		return providers.Shape{Name: "mig-psmdb", Members: n(3), CPU: q("1"), Memory: q("1Gi"), Storage: q("2Gi")}
	}
	with := func(f func(*providers.Shape)) providers.Shape {
		s := ok()
		f(&s)
		return s
	}
	testCases := []struct {
		name      string
		extension providers.Extension
		version   string
		shape     providers.Shape
		want      []providers.Refusal
	}{
		{name: "admitted", extension: providers.PSMDB, version: "0.7.0", shape: ok()},
		{
			name: "a name that isn't an RFC 1035 label", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.Name = "1-mongo" }),
			want:  []providers.Refusal{{Rule: providers.AdmitNameFormat}},
		},
		{
			name: "a name too long", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.Name = "a-mongodb-name-too-long" }),
			want:  []providers.Refusal{{Rule: providers.AdmitNameLength, Want: "22"}},
		},
		{
			name: "even members", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.Members = n(2) }),
			want:  []providers.Refusal{{Rule: providers.AdmitMembers}},
		},
		{
			name: "even config servers", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.ConfigServers = n(4) }),
			want:  []providers.Refusal{{Rule: providers.AdmitConfigServersOdd}},
		},
		{
			name: "one config server, shards of three", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.ConfigServers = n(1) }),
			want:  []providers.Refusal{{Rule: providers.AdmitConfigServersMin, Want: "3"}},
		},
		{
			name: "one config server, shards of one", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.ConfigServers, s.Members = n(1), n(1) }),
		},
		{
			name: "below the minimums", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.CPU, s.Memory, s.Storage = q("500m"), q("500M"), q("900M") }),
			want: []providers.Refusal{
				{Rule: providers.AdmitStorage, Want: "1G"},
				{Rule: providers.AdmitCPU, Want: "600m"},
				{Rule: providers.AdmitMemory, Want: "512M"},
			},
		},
		{
			name: "limits not set", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.CPU, s.Memory = nil, q("0") }),
			want: []providers.Refusal{
				{Rule: providers.AdmitCPU, Want: "600m"},
				{Rule: providers.AdmitMemory, Want: "512M"},
			},
		},
		{
			name: "limits not set, which 0.8.0 admits", extension: providers.PSMDB, version: "0.8.0",
			shape: with(func(s *providers.Shape) { s.CPU, s.Memory = nil, q("0") }),
		},
		{
			name: "limits not set, against the latest 0.7.x", extension: providers.PSMDB, version: "0.7.3",
			shape: with(func(s *providers.Shape) { s.CPU, s.Memory = nil, nil }),
			want: []providers.Refusal{
				{Rule: providers.AdmitCPU, Want: "600m"},
				{Rule: providers.AdmitMemory, Want: "512M"},
			},
		},
		{
			name: "0.8.0 checks the limits that are set", extension: providers.PSMDB, version: "0.8.0",
			shape: with(func(s *providers.Shape) { s.CPU, s.Memory, s.Storage = nil, q("500M"), q("900M") }),
			want: []providers.Refusal{
				{Rule: providers.AdmitStorage, Want: "1G"},
				{Rule: providers.AdmitMemory, Want: "512M"},
			},
		},
		{
			name: "storage unknown", extension: providers.PSMDB, version: "0.7.0",
			shape: with(func(s *providers.Shape) { s.Storage = nil }),
		},
		{
			name: "the minimums of an older release", extension: providers.PSMDB, version: "0.6.1",
			shape: with(func(s *providers.Shape) { s.Memory, s.Storage = q("512M"), q("1G") }),
			want: []providers.Refusal{
				{Rule: providers.AdmitStorage, Want: "1Gi"},
				{Rule: providers.AdmitMemory, Want: "512Mi"},
			},
		},
		{
			name: "an unknown release gets the latest's", extension: providers.PSMDB, version: "",
			shape: with(func(s *providers.Shape) { s.Memory = q("500M") }),
			want:  []providers.Refusal{{Rule: providers.AdmitMemory, Want: "512M"}},
		},
		{
			name: "PXC admits any shape the tool checks", extension: providers.PXC, version: "0.6.0",
			shape: providers.Shape{Name: "db", Members: n(2)},
		},
		{
			name: "the Instance CRD admits only an RFC 1035 name, whatever the provider", extension: providers.PXC, version: "0.6.0",
			shape: providers.Shape{Name: "1_x"},
			want:  []providers.Refusal{{Rule: providers.AdmitNameFormat}},
		},
		{
			name: "the Instance CRD admits a name of at most 63 characters", extension: providers.PostgreSQL, version: "0.6.0",
			shape: providers.Shape{Name: strings.Repeat("a", 64)},
			want:  []providers.Refusal{{Rule: providers.AdmitNameFormat}},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, providers.Admit(tc.extension, tc.version, tc.shape))
		})
	}
}
