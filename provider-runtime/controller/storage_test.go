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

package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestProvisionedStorageSize(t *testing.T) {
	t.Parallel()

	claim := func(requested, capacity string) corev1.PersistentVolumeClaim {
		var c corev1.PersistentVolumeClaim
		if requested != "" {
			c.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(requested)}
		}
		if capacity != "" {
			c.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(capacity)}
		}
		return c
	}

	tests := []struct {
		name   string
		claims []corev1.PersistentVolumeClaim
		want   string
	}{
		{name: "no claims"},
		{name: "no claim reports a size", claims: []corev1.PersistentVolumeClaim{claim("", "")}},
		{name: "one claim", claims: []corev1.PersistentVolumeClaim{claim("10Gi", "10Gi")}, want: "10Gi"},
		{
			name:   "the capacity, not the request, while a resize is under way",
			claims: []corev1.PersistentVolumeClaim{claim("25Gi", "10Gi")},
			want:   "10Gi",
		},
		{
			name:   "the smallest across claims a resize has partly grown",
			claims: []corev1.PersistentVolumeClaim{claim("25Gi", "25Gi"), claim("25Gi", "10Gi"), claim("25Gi", "25Gi")},
			want:   "10Gi",
		},
		{
			name:   "the request of a claim whose capacity is not reported yet",
			claims: []corev1.PersistentVolumeClaim{claim("25Gi", "25Gi"), claim("8Gi", "")},
			want:   "8Gi",
		},
		{
			name:   "the capacity a volume was provisioned with beyond the request",
			claims: []corev1.PersistentVolumeClaim{claim("10Gi", "12Gi"), claim("10Gi", "11Gi")},
			want:   "11Gi",
		},
		{
			name:   "units are compared by value",
			claims: []corev1.PersistentVolumeClaim{claim("", "10G"), claim("", "10Gi")},
			want:   "10G",
		},
		{
			name:   "a claim that reports no size is skipped",
			claims: []corev1.PersistentVolumeClaim{claim("", ""), claim("5Gi", "5Gi")},
			want:   "5Gi",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := ProvisionedStorageSize(tt.claims)

			if tt.want == "" {
				assert.False(t, ok)
				assert.True(t, got.IsZero())
				return
			}
			assert.True(t, ok)
			assert.Equal(t, tt.want, got.String())
		})
	}
}

// The size returned is a copy: changing it leaves the claim alone.
func TestProvisionedStorageSize_Copies(t *testing.T) {
	t.Parallel()

	claims := []corev1.PersistentVolumeClaim{{Status: corev1.PersistentVolumeClaimStatus{
		Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
	}}}

	got, ok := ProvisionedStorageSize(claims)
	assert.True(t, ok)
	got.Add(resource.MustParse("1Gi"))

	assert.Equal(t, "10Gi", claims[0].Status.Capacity.Storage().String())
}
