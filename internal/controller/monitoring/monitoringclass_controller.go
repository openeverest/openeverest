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

package monitoring

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	contractmonitoring "github.com/openeverest/openeverest/api/v2/contract/monitoring"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/controller/ssa"
)

// ClassCompatibilityReconciler publishes MonitoringClass.status.providers,
// the compatibility of the class with every installed Provider. The
// Accepted condition belongs to the class controller and is never written
// here.
type ClassCompatibilityReconciler struct {
	client.Client
}

// SetupWithManager sets up the controller with the Manager.
func (r *ClassCompatibilityReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("MonitoringClassCompatibility").
		For(&monitoringv1alpha1.MonitoringClass{}, builder.WithPredicates(predicate.Or(
			predicate.GenerationChangedPredicate{},
			acceptedChanged(),
		))).
		Watches(&corev1alpha1.Provider{},
			handler.EnqueueRequestsFromMapFunc(r.enqueueAllClasses),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Complete(r)
}

// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses/status,verbs=patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers,verbs=get;list;watch

// Reconcile recomputes the compatibility matrix of one class.
func (r *ClassCompatibilityReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	class := &monitoringv1alpha1.MonitoringClass{}
	if err := r.Get(ctx, req.NamespacedName, class); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	providers := &corev1alpha1.ProviderList{}
	if err := r.List(ctx, providers); err != nil {
		return ctrl.Result{}, fmt.Errorf("list Providers: %w", err)
	}
	slices.SortFunc(providers.Items, func(a, b corev1alpha1.Provider) int { return strings.Compare(a.Name, b.Name) })

	entries := make([]any, 0, len(providers.Items))
	for i := range providers.Items {
		pc := providerCompatibility(&providers.Items[i], class)
		entry, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&pc)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("convert compatibility with Provider %q: %w", providers.Items[i].Name, err)
		}
		entries = append(entries, entry)
	}
	return ctrl.Result{}, ssa.ApplyStatus(ctx, r.Client, class, contractmonitoring.CompatibilityFieldOwner,
		map[string]any{"providers": entries},
	)
}

// acceptedChanged passes an update that changes the class's Accepted
// condition, which turns a fitting class from Pending to Compatible and
// back.
func acceptedChanged() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			accepted := func(obj client.Object) *metav1.Condition {
				class, ok := obj.(*monitoringv1alpha1.MonitoringClass)
				if !ok {
					return nil
				}
				return meta.FindStatusCondition(class.Status.Conditions, monitoringv1alpha1.MonitoringClassConditionAccepted)
			}
			before, after := accepted(e.ObjectOld), accepted(e.ObjectNew)
			if before == nil || after == nil {
				return before != after
			}
			return before.Status != after.Status || before.ObservedGeneration != after.ObservedGeneration
		},
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

func (r *ClassCompatibilityReconciler) enqueueAllClasses(ctx context.Context, obj client.Object) []reconcile.Request {
	classes := &monitoringv1alpha1.MonitoringClassList{}
	if err := r.List(ctx, classes); err != nil {
		log.FromContext(ctx).Error(err, "List MonitoringClasses for Provider", "provider", obj.GetName())
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(classes.Items))
	for i := range classes.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&classes.Items[i])})
	}
	return reqs
}
