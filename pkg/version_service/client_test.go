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

package versionservice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetEverestMetadataDropsOpenEverestV2(t *testing.T) {
	t.Parallel()

	// A metadata source that lists OpenEverest 2 releases next to v1 ones.
	const fixture = `{"versions":[` +
		`{"version":"1.17.0"},` +
		`{"version":"2.0.0"},` +
		`{"version":"1.18.0"},` +
		`{"version":"2.0.0-rc1"},` +
		`{"version":"2.1.3"},` +
		`{"version":"1.18.1"}` +
		`]}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/metadata/v1/everest", r.URL.Path)
		w.Header().Add("content-type", "application/json")
		_, err := w.Write([]byte(fixture))
		assert.NoError(t, err)
	}))
	defer ts.Close()

	meta, err := New(ts.URL).GetEverestMetadata(context.Background())
	require.NoError(t, err)

	got := make([]string, 0, len(meta.GetVersions()))
	for _, v := range meta.GetVersions() {
		got = append(got, v.GetVersion())
	}
	assert.Equal(t, []string{"1.17.0", "1.18.0", "1.18.1"}, got)
}
