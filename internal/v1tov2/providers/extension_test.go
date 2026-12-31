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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

func TestParsePins(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		values  []string
		want    map[providers.Extension]string
		wantErr []string
	}{
		{name: "none", want: make(map[providers.Extension]string)},
		{
			name:   "engines and index entries",
			values: []string{"pxc=0.5.1", "percona-server-mongodb=0.6.1", "postgresql=0.8.0-rc.1", "monitoring-pmm=0.1.0"},
			want: map[providers.Extension]string{
				providers.PXC:        "0.5.1",
				providers.PSMDB:      "0.6.1",
				providers.PostgreSQL: "0.8.0-rc.1",
				providers.PMM:        "0.1.0",
			},
		},
		{
			name:   "the same pin twice",
			values: []string{"psmdb=0.6.1", "percona-server-mongodb=0.6.1"},
			want:   map[providers.Extension]string{providers.PSMDB: "0.6.1"},
		},
		{
			name:   "every mistake at once",
			values: []string{"psmdb", "=0.6.1", "mysql=0.5.1", "pxc=0.5", "psmdb=0.6.1", "psmdb=0.6.0"},
			wantErr: []string{
				`--provider "psmdb": want <engine>=<version>`,
				`--provider "=0.6.1": want <engine>=<version>`,
				`--provider "mysql=0.5.1": unknown engine "mysql": use one of pxc, psmdb, postgresql, pmm`,
				`--provider "pxc=0.5": "0.5" is not a SemVer version`,
				"--provider pins psmdb twice: 0.6.1 and 0.6.0",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := providers.ParsePins(tt.values)
			if tt.wantErr != nil {
				for _, want := range tt.wantErr {
					require.ErrorContains(t, err, want)
				}
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseExtension(t *testing.T) {
	t.Parallel()

	for _, e := range providers.Extensions() {
		got, err := providers.ParseExtension(string(e))
		require.NoError(t, err)
		assert.Equal(t, e, got)
	}
	got, err := providers.ParseExtension("percona-postgresql")
	require.NoError(t, err)
	assert.Equal(t, providers.PostgreSQL, got)
}
