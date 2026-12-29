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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ProvisionedStorageSize returns the smallest size among the claims, which
// is the size every one of their volumes has. A claim counts with the
// capacity its volume has (status.capacity), or with the size it requests
// while that is not reported yet, such as before the volume is bound. A
// resize that has grown some of the volumes therefore reads as the old size
// until every one has grown. ok is false when no claim reports a size.
//
// Pass the claims of one component's pods, and report the result with
// Status.WithStorageSize. Listing them needs a kubebuilder RBAC marker for
// list on persistentvolumeclaims:
//
//	claims := &corev1.PersistentVolumeClaimList{}
//	if err := c.List(claims, client.MatchingLabels{"app.kubernetes.io/component": "mongod"}); err != nil {
//		return controller.Status{}, err
//	}
//	if size, ok := controller.ProvisionedStorageSize(claims.Items); ok {
//		status = status.WithStorageSize("engine", size)
//	}
func ProvisionedStorageSize(claims []corev1.PersistentVolumeClaim) (resource.Quantity, bool) {
	var smallest resource.Quantity
	found := false
	for i := range claims {
		size, ok := claims[i].Status.Capacity[corev1.ResourceStorage]
		if !ok {
			size, ok = claims[i].Spec.Resources.Requests[corev1.ResourceStorage]
		}
		if !ok {
			continue
		}
		if !found || size.Cmp(smallest) < 0 {
			smallest, found = size.DeepCopy(), true
		}
	}

	return smallest, found
}
