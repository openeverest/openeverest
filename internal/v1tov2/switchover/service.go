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
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// defaultServerService is the name of the server's Service when v1's
// values don't give one. CoreValues sets it in v2's values, so v2's chart
// renders the Service under the same name.
const defaultServerService = platform.DefaultServerServiceName

// kindService is the kind of a Service.
const kindService = "Service"

// serverServiceName returns the name of the server's Service, as v1's
// values give it: v2's chart names it alike, from the same value, which
// switch carries over.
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

// handOverService changes v1's server Service, in place, into the one v2's
// core chart renders, and gives it to v2's core release, which leaves it
// out of its install. Deleting it and letting v2 create it again would
// change its address: a LoadBalancer's IP or hostname, a NodePort's port,
// on which DNS records, bookmarks and firewall rules rely. So it keeps its
// cluster IPs, node ports and load balancer IP, and takes the rest from
// v2: selector, ports, type, labels. A helm upgrade of v2 adopts it, since
// it carries the release's ownership metadata.
func (s *switcher) handOverService(ctx context.Context, sc *steps.Context, l *state.Ledger, v1 map[string]any) error {
	name := serverServiceName(v1)
	ref, ok := v1ServerService(l, s.o.SystemNamespace, name)
	if !ok {
		return nil
	}
	live := &corev1.Service{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, live); err != nil {
		if apierrors.IsNotFound(err) {
			return nil // v2 creates it
		}
		return fmt.Errorf("read the Service %s: %w", ref.Key(), err)
	}
	if live.UID != ref.UID {
		sc.Out.Actionf("another Service has the name %s now: left as it is", ref.Key())
		return nil
	}
	rendered, err := s.renderedServerService(ctx, sc, l, ref)
	if err != nil {
		return err
	}
	if rendered == nil {
		sc.Out.Actionf("v2's chart renders no Service %s: left as it is", ref.Key())
		return nil
	}
	// v1's and v2's releases may have the same name: whether the Service
	// is v2's shows in its spec, not in its ownership.
	want := handedOverService(live, rendered, s.coreRelease(sc.Lock), s.o.SystemNamespace)
	done, err := handedOver(ctx, sc.Client, live, want)
	if err != nil {
		return err
	}
	if done {
		sc.Out.Log().Printf("the Service %s is v2's already", ref.Key())
		return nil
	}
	if err := sc.Client.Update(ctx, want); err != nil {
		return fmt.Errorf("hand the Service %s over to v2: %w", ref.Key(), err)
	}
	sc.Out.Actionf("hand the Service %s over to v2, with its cluster IP and node ports", ref.Key())
	return nil
}

// renderedServerService returns the Service ref as v2's core chart renders
// it, nil if it renders none.
func (s *switcher) renderedServerService(ctx context.Context, sc *steps.Context, l *state.Ledger, ref kube.ObjRef) (*corev1.Service, error) {
	releases, err := s.renderV2(ctx, sc, l)
	if err != nil {
		return nil, err
	}
	for _, rel := range releases {
		if !rel.core {
			continue
		}
		for _, o := range rel.objects {
			if !o.is(ref) || o.obj == nil {
				continue
			}
			svc := &corev1.Service{}
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.obj.Object, svc); err != nil {
				return nil, fmt.Errorf("read the Service %s v2 renders: %w", ref.Key(), err)
			}
			return svc, nil
		}
	}
	return nil, nil //nolint:nilnil // none
}

// handedOverService returns live as v2 renders it, rendered, owned by v2's
// release in namespace, with live's address kept: cluster IPs, node ports,
// health check node port and load balancer IP, where rendered leaves them
// to the cluster.
func handedOverService(live, rendered *corev1.Service, release, namespace string) *corev1.Service {
	out := live.DeepCopy()
	out.Labels = maps.Clone(live.Labels)
	if out.Labels == nil {
		out.Labels = make(map[string]string)
	}
	maps.Copy(out.Labels, rendered.Labels)
	out.Labels[managedByLabel] = helmManagedBy
	out.Annotations = maps.Clone(live.Annotations)
	if out.Annotations == nil {
		out.Annotations = make(map[string]string)
	}
	maps.Copy(out.Annotations, rendered.Annotations)
	out.Annotations[helmReleaseNameAnnotation] = release
	out.Annotations[helmReleaseNamespaceAnnotation] = namespace

	spec := *rendered.Spec.DeepCopy()
	spec.ClusterIP, spec.ClusterIPs = live.Spec.ClusterIP, live.Spec.ClusterIPs
	if spec.IPFamilies == nil {
		spec.IPFamilies = live.Spec.IPFamilies
	}
	if spec.IPFamilyPolicy == nil {
		spec.IPFamilyPolicy = live.Spec.IPFamilyPolicy
	}
	if spec.Type == "" {
		spec.Type = corev1.ServiceTypeClusterIP
	}
	exposed := spec.Type == corev1.ServiceTypeNodePort || spec.Type == corev1.ServiceTypeLoadBalancer
	for i := range spec.Ports {
		p := &spec.Ports[i]
		if !exposed {
			p.NodePort = 0
			continue
		}
		if p.NodePort == 0 {
			p.NodePort = liveNodePort(live, *p)
		}
	}
	if spec.Type == corev1.ServiceTypeLoadBalancer {
		if spec.LoadBalancerIP == "" {
			spec.LoadBalancerIP = live.Spec.LoadBalancerIP
		}
		if spec.HealthCheckNodePort == 0 && spec.ExternalTrafficPolicy == live.Spec.ExternalTrafficPolicy {
			spec.HealthCheckNodePort = live.Spec.HealthCheckNodePort
		}
	}
	out.Spec = spec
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

// liveNodePort returns the node port live allocated to the port p
// matches, by name, else by port and protocol, 0 if none.
func liveNodePort(live *corev1.Service, p corev1.ServicePort) int32 {
	protocol := func(pr corev1.Protocol) corev1.Protocol {
		if pr == "" {
			return corev1.ProtocolTCP
		}
		return pr
	}
	for _, lp := range live.Spec.Ports {
		if p.Name != "" && lp.Name == p.Name {
			return lp.NodePort
		}
	}
	for _, lp := range live.Spec.Ports {
		if lp.Port == p.Port && protocol(lp.Protocol) == protocol(p.Protocol) {
			return lp.NodePort
		}
	}
	return 0
}

// verifyService checks the server's Service is as v2 renders it, with its
// address kept, if switch handed it over.
func (s *switcher) verifyService(ctx context.Context, sc *steps.Context, l *state.Ledger, v1 map[string]any) error {
	ref, ok := v1ServerService(l, s.o.SystemNamespace, serverServiceName(v1))
	if !ok {
		return nil
	}
	live := &corev1.Service{}
	if err := sc.Client.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != ref.UID {
		return nil
	}
	rendered, err := s.renderedServerService(ctx, sc, l, ref)
	if err != nil || rendered == nil {
		return err
	}
	done, err := handedOver(ctx, sc.Client, live, handedOverService(live, rendered, s.coreRelease(sc.Lock), s.o.SystemNamespace))
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("the Service %s isn't v2's yet", ref.Key())
	}
	return nil
}
