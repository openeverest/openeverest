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

package reconciler

import (
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

const (
	stoppingMessage = "Waiting for the instance to stop"
	startingMessage = "Waiting for the instance to start"
)

// stopAwareStatus reconciles the provider's report with spec.lifecycle, so a
// provider only has to report Stopped once the operator has stopped the
// engine.
func stopAwareStatus(in *oecorev1.Instance, reported controller.Status) (controller.Status, string) {
	if in.StopRequested() {
		if reported.Stopped {
			return reported, oecorev1.ReasonStopped
		}
		reported.Converged = false
		if reported.Message == "" {
			reported.Message = stoppingMessage
		}
		return reported, oecorev1.ReasonStopping
	}

	if lifecycleStarting(in) && (reported.Stopped || !reported.Converged) {
		reported.Converged = false
		if reported.Message == "" || reported.Available == controller.Unavailable {
			reported.Message = startingMessage
		}
		return reported, oecorev1.ReasonStarting
	}

	if reported.Stopped {
		reported.Stopped = false
		reported.Converged = false
		reported.Problems = append(slices.Clip(reported.Problems), controller.Problem{
			Reason:  "StoppedOutsideOpenEverest",
			Message: "the engine was stopped outside OpenEverest",
		})
		return reported, ""
	}

	return reported, ""
}

func lifecycleStarting(in *oecorev1.Instance) bool {
	stopped := meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionStopped)
	return stopped != nil && (stopped.Status == metav1.ConditionTrue ||
		stopped.Reason == oecorev1.ReasonStarting)
}

// lifecycleChanged passes Instance updates that stop or start it, so the
// Backups and Restores held while it is stopped continue once it starts.
func lifecycleChanged() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			old, oldOK := e.ObjectOld.(*oecorev1.Instance)
			updated, updatedOK := e.ObjectNew.(*oecorev1.Instance)
			return oldOK && updatedOK && old.StopRequested() != updated.StopRequested()
		},
	}
}
