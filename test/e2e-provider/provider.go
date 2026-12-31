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

package main

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func (*provider) Validate(controller.ValidationInput) controller.ValidationResult {
	return controller.ValidationResult{}
}

func (*provider) Sync(c *controller.Context) error {
	dataSource, err := c.ReconcileDataSource()
	if err != nil {
		return fmt.Errorf("reconcile data source: %w", err)
	}
	if !dataSource.Done {
		return controller.WaitFor(dataSource.Message)
	}
	if dataSource.State == controller.DataSourceStateFailed {
		return fmt.Errorf("seed instance from backup: %s", dataSource.Message)
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      c.Name() + "-engine",
			Namespace: c.Namespace(),
			Labels:    c.PodLabels("engine"),
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:  "engine",
				Image: "registry.k8s.io/pause:3.10",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1m"),
						corev1.ResourceMemory: resource.MustParse("8Mi"),
					},
				},
			}},
		},
	}
	if err := c.Apply(pod); err != nil {
		return fmt.Errorf("apply test workload pod: %w", err)
	}

	current := &corev1.Pod{}
	if err := c.Client().Get(c.Context(), types.NamespacedName{
		Namespace: c.Namespace(),
		Name:      pod.Name,
	}, current); err != nil {
		if apierrors.IsNotFound(err) {
			return controller.WaitFor("waiting for the test workload pod")
		}
		return fmt.Errorf("get test workload pod: %w", err)
	}
	for _, condition := range current.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return nil
		}
	}
	return controller.WaitFor("waiting for the test workload pod to become ready")
}

func (*provider) Status(c *controller.Context) (controller.Status, error) {
	pod := &corev1.Pod{}
	if err := c.Client().Get(c.Context(), types.NamespacedName{
		Namespace: c.Namespace(),
		Name:      c.Name() + "-engine",
	}, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return controller.Progressing("waiting for the test workload pod"), nil
		}
		return controller.Status{}, fmt.Errorf("get test workload pod status: %w", err)
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return controller.Ready(), nil
		}
	}
	return controller.Progressing("waiting for the test workload pod to become ready"), nil
}

func (*provider) Cleanup(*controller.Context) error {
	return nil
}
