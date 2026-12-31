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
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/controller/serverservice"
	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// defaultServerService is the name of the server's Service when v1's
// values don't give one.
const defaultServerService = names.DefaultServerService

// The kinds of a Service and a Namespace.
const (
	kindService   = "Service"
	kindNamespace = "Namespace"
)

// serverServiceName returns the name of v1's server's Service, as v1's
// values give it.
func serverServiceName(v1 map[string]any) string {
	if name := lookup(v1, []string{keyServer, "service", "name"}); name != nil {
		if s, ok := name.(string); ok && s != "" {
			return s
		}
	}
	return defaultServerService
}

// v1ServerService returns the record of the server's Service in the v1
// releases' manifests, if one renders it.
func v1ServerService(l *state.Ledger, namespace, name string) (kube.ObjRef, bool) {
	for _, rel := range l.V1Releases {
		for _, r := range rel.Objects {
			if r.Kind == kindService && r.Namespace == namespace && r.Name == name {
				return r, true
			}
		}
	}
	return kube.ObjRef{}, false
}

// handOverService keeps v1's server Service, in place, under its v1 name,
// and gives it to v2's controller rather than to a Helm release. Deleting
// it and letting v2 create it again would change its address: a
// LoadBalancer's IP or hostname, a NodePort's port, on which DNS records,
// bookmarks, Ingresses and firewall rules rely. No Helm release owns it, so
// no upgrade of the core chart deletes it, whatever its values; v2's chart
// has a Service of its own, openeverest-server. So it loses Helm's
// ownership metadata and every mark of a GitOps controller that applied
// v1, so that pruning or deleting v1's Application doesn't delete it,
// gets common.ServerServiceLabel, and selects v2's server, on the server's
// port. Its type, addresses, node ports and other annotations stay; the
// controller keeps its selector and target ports from then on.
func (s *switcher) handOverService(ctx context.Context, sc *steps.Context, l *state.Ledger, v1 map[string]any) error {
	ref, live, err := s.liveServerService(ctx, sc, l, v1)
	if err != nil || live == nil {
		return err
	}
	want := handedOverService(live)
	done, err := handedOver(ctx, sc.Client, live, want)
	if err != nil {
		return err
	}
	if done {
		sc.Out.Log().Printf("the Service %s is v2's already", ref.Key())
		return nil
	}
	// Update carries the resourceVersion read: it fails rather than
	// overwrite a change made since.
	if err := sc.Client.Update(ctx, want); err != nil {
		return fmt.Errorf("hand the Service %s over to v2: %w", ref.Key(), err)
	}
	sc.Out.Actionf("hand the Service %s over to v2's controller, with its address, and out of v1's Helm release and GitOps", ref.Key())
	return nil
}

// liveServerService returns v1's server Service, nil when it is gone or
// another Service has its name now.
func (s *switcher) liveServerService(ctx context.Context, sc *steps.Context, l *state.Ledger, v1 map[string]any) (kube.ObjRef, *corev1.Service, error) {
	ref, ok := v1ServerService(l, s.o.SystemNamespace, serverServiceName(v1))
	if !ok {
		return ref, nil, nil
	}
	live := &corev1.Service{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, live); err != nil {
		if apierrors.IsNotFound(err) {
			sc.Out.Actionf("no Service %s: v2 is reached at its own, %s", ref.Key(), names.V2ServerService)
			return ref, nil, nil
		}
		return ref, nil, fmt.Errorf("read the Service %s: %w", ref.Key(), err)
	}
	if live.UID != ref.UID {
		sc.Out.Actionf("another Service has the name %s now: left as it is", ref.Key())
		return ref, nil, nil
	}
	return ref, live, nil
}

// handedOverService returns live as switch hands it over: without Helm's
// ownership metadata or GitOps marks, with common.ServerServiceLabel, and
// pointed at v2's server as the controller keeps it.
func handedOverService(live *corev1.Service) *corev1.Service {
	out := serverservice.Pointed(live)
	out.Labels = make(map[string]string, len(live.Labels)+1)
	for k, v := range live.Labels {
		if (k == managedByLabel && v == helmManagedBy) || gitops.IsKey(k, true) {
			continue
		}
		out.Labels[k] = v
	}
	out.Labels[common.ServerServiceLabel] = common.ServerServiceValue
	out.Annotations = make(map[string]string, len(live.Annotations))
	for k, v := range live.Annotations {
		if k == helmReleaseNameAnnotation || k == helmReleaseNamespaceAnnotation || gitops.IsKey(k, false) {
			continue
		}
		out.Annotations[k] = v
	}
	if len(out.Annotations) == 0 {
		out.Annotations = nil
	}
	return out
}

// handedOver reports whether live is want already, once the API server
// defaulted want, which a dry run of its update shows.
func handedOver(ctx context.Context, c client.Client, live, want *corev1.Service) (bool, error) {
	defaulted := want.DeepCopy()
	if err := c.Update(ctx, defaulted, client.DryRunAll); err != nil {
		return false, fmt.Errorf("check the Service %s/%s: %w", want.Namespace, want.Name, err)
	}
	return equality.Semantic.DeepEqual(live.Spec, defaulted.Spec) &&
		maps.Equal(live.Labels, defaulted.Labels) && maps.Equal(live.Annotations, defaulted.Annotations), nil
}

// verifyService checks that switch handed v1's server Service over, if it
// is still there: the controller may have pointed it at the server since,
// which is what switch wrote.
func (s *switcher) verifyService(ctx context.Context, sc *steps.Context, l *state.Ledger, v1 map[string]any) error {
	ref, live, err := s.liveServerService(ctx, sc, l, v1)
	if err != nil || live == nil {
		return err
	}
	done, err := handedOver(ctx, sc.Client, live, handedOverService(live))
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("the Service %s isn't v2's yet", ref.Key())
	}
	return nil
}
