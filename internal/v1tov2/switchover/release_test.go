// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package switchover

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// TestV1APIServicesGone checks what remove-v1-release waits for against
// the API server, whose discovery fails for staleGroup in every test.
// With a baseline that doesn't know it, as when it breaks during switch,
// it doesn't stop the step, though verify fails on it; v1's APIService of
// the same group, gone but its group still failing, does.
func TestV1APIServicesGone(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	c := kubetest.Client(t, cfg)
	installCRDs(t, cfg, c)
	sc := fakeContext(c, &bytes.Buffer{})
	sc.REST = cfg
	ctx := t.Context()

	// v1's packageserver, gone; nothing was broken before switch.
	l := &state.Ledger{
		APIServices:    []kube.ObjRef{{APIVersion: "apiregistration.k8s.io/v1", Kind: "APIService", Name: "v1.packages.operators.coreos.com", UID: "gone"}},
		SwitchSnapshot: &state.PodSnapshot{},
	}
	done, status, err := v1APIServicesGone(ctx, sc, l, nil)
	require.NoError(t, err)
	assert.True(t, done, "breakage unrelated to v1 stops step 8: %s", status)
	whole, _, err := apiWhole(ctx, sc, l)
	require.NoError(t, err)
	assert.False(t, whole, "verify sees the breakage that is new")

	// v1's APIService of staleGroup, gone (another object has its name),
	// whose group discovery still fails.
	l.APIServices = []kube.ObjRef{{APIVersion: "apiregistration.k8s.io/v1", Kind: "APIService", Name: "v1beta1." + staleGroup, UID: "v1s"}}
	done, status, err = v1APIServicesGone(ctx, sc, l, nil)
	require.NoError(t, err)
	assert.False(t, done)
	assert.Contains(t, status, "discovery fails for "+staleGroup+"/v1beta1")
}
