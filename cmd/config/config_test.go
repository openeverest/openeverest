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

package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseConfigAccessTokenTTL(t *testing.T) {
	tests := []struct {
		ttl     string
		want    time.Duration
		wantErr bool
	}{
		{ttl: "", want: 15 * time.Minute},
		{ttl: "1s", want: time.Second},
		{ttl: "1h", want: time.Hour},
		{ttl: "0", wantErr: true},
		{ttl: "500ms", wantErr: true},
		{ttl: "-1m", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.ttl, func(t *testing.T) {
			t.Setenv("NAMESPACE", "everest-system")
			if tt.ttl != "" {
				t.Setenv("ACCESS_TOKEN_TTL", tt.ttl)
			}
			c, err := ParseConfig()
			if tt.wantErr {
				require.ErrorContains(t, err, "ACCESS_TOKEN_TTL must be at least 1s")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, c.AccessTokenTTL)
		})
	}
}

func TestParseConfigReviewRequestsInFlightPerUser(t *testing.T) {
	tests := []struct {
		value   string
		want    int
		wantErr bool
	}{
		{value: "", want: 16},
		{value: "1", want: 1},
		{value: "32", want: 32},
		{value: "0", wantErr: true},
		{value: "-1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("NAMESPACE", "everest-system")
			if tt.value != "" {
				t.Setenv("REVIEW_REQUESTS_IN_FLIGHT_PER_USER", tt.value)
			}
			c, err := ParseConfig()
			if tt.wantErr {
				require.ErrorContains(t, err, "REVIEW_REQUESTS_IN_FLIGHT_PER_USER must be at least 1")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, c.ReviewRequestsInFlightPerUser)
		})
	}
}

func TestParseConfigEventStreamsPerUser(t *testing.T) {
	tests := []struct {
		value   string
		want    int
		wantErr bool
	}{
		{value: "", want: 5},
		{value: "1", want: 1},
		{value: "20", want: 20},
		{value: "0", wantErr: true},
		{value: "-1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("NAMESPACE", "everest-system")
			if tt.value != "" {
				t.Setenv("EVENT_STREAMS_PER_USER", tt.value)
			}
			c, err := ParseConfig()
			if tt.wantErr {
				require.ErrorContains(t, err, "EVENT_STREAMS_PER_USER must be at least 1")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, c.EventStreamsPerUser)
		})
	}
}

func TestParseConfigMetricsBindAddress(t *testing.T) {
	tests := []struct {
		value       string
		wantEnabled bool
	}{
		{value: "", wantEnabled: false},
		{value: "0", wantEnabled: false},
		{value: ":8082", wantEnabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("NAMESPACE", "everest-system")
			t.Setenv("METRICS_BIND_ADDRESS", tt.value)
			c, err := ParseConfig()
			require.NoError(t, err)
			assert.Equal(t, tt.wantEnabled, c.MetricsEnabled())
		})
	}
}
