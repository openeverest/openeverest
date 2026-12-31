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

// Package serverservice keeps the Services of core's namespace that carry
// common.ServerServiceLabel pointing at the server. openeverest-v1-to-v2
// keeps the Service of OpenEverest v1's server, under its v1 name, so that
// users' Ingresses, DNS records, load balancer addresses and port-forwards
// keep working; no Helm release owns it, so that no upgrade of the core
// chart, with --reset-values or a values file of its own, deletes it and
// releases its address.
package serverservice

import (
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/openeverest/openeverest/v2/internal/common"
)

// FieldOwner is the field manager of what the controller writes on the
// Services it keeps.
const FieldOwner = "openeverest-server-service"

// Reconciler keeps each Service of Namespace that carries
// common.ServerServiceLabel selecting the server's pods, and forwarding each
// of its ports to the server's port. It leaves the rest as it is: the type,
// the addresses, the ports' numbers and the annotations, which the user
// owns. It sets no owner reference and never deletes the Service.
type Reconciler struct {
	client.Client

	// Namespace is core's namespace: only its Services are kept.
	Namespace string
}

// Reconcile points the Service at the server, if it carries the label.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.Namespace != r.Namespace {
		return ctrl.Result{}, nil
	}
	svc := &corev1.Service{}
	if err := r.Get(ctx, req.NamespacedName, svc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !Marked(svc) || !svc.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	want := Pointed(svc)
	if equality.Semantic.DeepEqual(want.Spec, svc.Spec) {
		return ctrl.Result{}, nil
	}
	// Update carries the resourceVersion read: a change made since fails
	// it, and the next reconcile starts from that change.
	if err := r.Update(ctx, want, client.FieldOwner(FieldOwner)); err != nil {
		return ctrl.Result{}, fmt.Errorf("point the Service %s/%s at the server: %w", svc.Namespace, svc.Name, err)
	}
	log.FromContext(ctx).Info("Pointed the Service at the server", "service", req.NamespacedName)
	return ctrl.Result{}, nil
}

// Marked reports whether svc carries common.ServerServiceLabel.
func Marked(svc *corev1.Service) bool {
	return svc.Labels[common.ServerServiceLabel] == common.ServerServiceValue
}

// Pointed returns svc pointed at the server: selecting the server's pods,
// and with every port forwarded to the server's port. An ExternalName
// Service has no selector, and is returned as it is.
func Pointed(svc *corev1.Service) *corev1.Service {
	out := svc.DeepCopy()
	if out.Spec.Type == corev1.ServiceTypeExternalName {
		return out
	}
	out.Spec.Selector = maps.Clone(common.ServerSelectorLabels())
	for i := range out.Spec.Ports {
		out.Spec.Ports[i].TargetPort = intstr.FromInt32(common.ServerPort)
	}
	return out
}

// SetupWithManager watches the Services that carry the label. The manager's
// cache must hold only those of Namespace (CacheOptions), so that the
// controller doesn't cache every Service of the cluster.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("server-service").
		For(&corev1.Service{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetNamespace() == r.Namespace && o.GetLabels()[common.ServerServiceLabel] == common.ServerServiceValue
		}))).
		Complete(r)
}
