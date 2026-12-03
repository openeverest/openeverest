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

package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewRequirement(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc   string
		object string
		want   Requirement
	}{
		{desc: "cluster", object: "prod", want: Requirement{Resource: "r", Action: "a", Cluster: "prod"}},
		{desc: "cluster-scoped", object: "prod/pbm", want: Requirement{Resource: "r", Action: "a", Cluster: "prod", Name: "pbm"}},
		{
			desc:   "namespaced",
			object: "prod/ns1/db1",
			want:   Requirement{Resource: "r", Action: "a", Cluster: "prod", Namespace: "ns1", Name: "db1"},
		},
		{
			desc:   "namespace-wide",
			object: "prod/ns1/*",
			want:   Requirement{Resource: "r", Action: "a", Cluster: "prod", Namespace: "ns1", Name: "*"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			got := NewRequirement("r", "a", tc.object)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, "r:a:"+tc.object, got.String())
		})
	}
}
