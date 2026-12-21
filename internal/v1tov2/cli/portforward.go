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

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// service is a Service of the cluster, and one of its ports.
type service struct {
	Namespace, Name string
	Port            int32
	// host is the name of the URL that named it.
	host string
}

// errNoService is the error of a Service the cluster doesn't have.
var errNoService = errors.New("no Service")

func (s service) String() string {
	return fmt.Sprintf("%s/%s:%d", s.Namespace, s.Name, s.Port)
}

// serviceOf returns the Service rawURL names by its cluster DNS name,
// <name>.<namespace>.svc or <name>.<namespace>.svc.<cluster domain>, with
// the URL's port, or the scheme's. Such a name usually resolves inside the
// cluster only: v1 talks to the PMM server from there, the tool usually
// doesn't.
func serviceOf(rawURL string) (service, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return service{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	labels := strings.Split(host, ".")
	if len(labels) < 3 || labels[2] != "svc" ||
		len(validation.IsDNS1035Label(labels[0])) > 0 || len(validation.IsDNS1123Label(labels[1])) > 0 {
		return service{}, false
	}
	for _, l := range labels[3:] {
		if len(validation.IsDNS1123Label(l)) > 0 {
			return service{}, false
		}
	}
	s := service{Namespace: labels[1], Name: labels[0], host: host}
	switch p := u.Port(); {
	case p != "":
		n, err := strconv.ParseInt(p, 10, 32)
		if err != nil {
			return service{}, false
		}
		s.Port = int32(n)
	case u.Scheme == "http":
		s.Port = 80
	default:
		s.Port = 443
	}
	return s, true
}

// backendOf returns a ready Pod behind port s.Port of Service s, and the
// port of the Pod it goes to, as the Service's EndpointSlices give them.
func backendOf(ctx context.Context, c client.Reader, s service) (string, int32, error) {
	portName, err := portNameOf(ctx, c, s)
	if err != nil {
		return "", 0, err
	}
	var slices discoveryv1.EndpointSliceList
	if err := c.List(ctx, &slices, client.InNamespace(s.Namespace),
		client.MatchingLabels{discoveryv1.LabelServiceName: s.Name},
	); err != nil {
		return "", 0, fmt.Errorf("list the EndpointSlices of Service %s/%s: %w", s.Namespace, s.Name, err)
	}
	for i := range slices.Items {
		if pod, port := readyPodOf(&slices.Items[i], portName); pod != "" {
			return pod, port, nil
		}
	}
	return "", 0, fmt.Errorf("service %s/%s has no ready Pod behind port %d", s.Namespace, s.Name, s.Port)
}

// portNameOf returns the name of TCP port s.Port of Service s.
func portNameOf(ctx context.Context, c client.Reader, s service) (string, error) {
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: s.Name}, &svc); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w %s/%s", errNoService, s.Namespace, s.Name)
		}
		return "", fmt.Errorf("read Service %s/%s: %w", s.Namespace, s.Name, err)
	}
	for _, p := range svc.Spec.Ports {
		if p.Port == s.Port && (p.Protocol == "" || p.Protocol == corev1.ProtocolTCP) {
			return p.Name, nil
		}
	}
	return "", fmt.Errorf("service %s/%s has no TCP port %d", s.Namespace, s.Name, s.Port)
}

// readyPodOf returns a ready Pod of es, and its port named portName, or ""
// when es has none.
func readyPodOf(es *discoveryv1.EndpointSlice, portName string) (string, int32) {
	var target int32
	for _, p := range es.Ports {
		if p.Port != nil && p.Name != nil && *p.Name == portName {
			target = *p.Port
		}
	}
	if target == 0 {
		return "", 0
	}
	for _, e := range es.Endpoints {
		ready := e.Conditions.Ready == nil || *e.Conditions.Ready
		if ready && e.TargetRef != nil && e.TargetRef.Kind == "Pod" {
			return e.TargetRef.Name, target
		}
	}
	return "", 0
}

// portForward forwards a local port to port s.Port of Service s, as
// kubectl port-forward service/<name> does, until ctx is done or stop is
// called. It returns the local address. It changes nothing in the
// cluster.
func portForward(ctx context.Context, cfg *rest.Config, c client.Reader, s service) (string, func(), error) {
	pod, port, err := backendOf(ctx, c, s)
	if err != nil {
		return "", nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return "", nil, fmt.Errorf("port-forward to Service %s: %w", s, err)
	}
	u := cs.CoreV1().RESTClient().Post().Namespace(s.Namespace).Resource("pods").Name(pod).SubResource("portforward").URL()
	transport, upgrader, err := spdy.RoundTripperFor(cfg)
	if err != nil {
		return "", nil, fmt.Errorf("port-forward to Service %s: %w", s, err)
	}
	dialer := spdy.NewDialerForStreaming(upgrader, &http.Client{Transport: transport}, http.MethodPost, u)
	// As kubectl: WebSockets first, SPDY on clusters that don't take them.
	if ws, err := portforward.NewSPDYOverWebsocketDialerForStreaming(u, cfg); err == nil {
		dialer = portforward.NewFallbackDialerForStreaming(ws, dialer, func(err error) bool {
			return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
		})
	}
	fwCtx, stop := context.WithCancel(ctx)
	ready := make(chan struct{})
	fw, err := portforward.NewOnAddressesForStreamingWithContext(fwCtx, dialer, []string{"127.0.0.1"},
		[]string{"0:" + strconv.Itoa(int(port))}, ready, io.Discard, io.Discard,
	)
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("port-forward to Service %s: %w", s, err)
	}
	done := make(chan error, 1)
	go func() { done <- fw.ForwardPorts() }()
	select {
	case <-ready:
	case err := <-done:
		stop()
		if err == nil {
			err = errors.New("stopped")
		}
		return "", nil, fmt.Errorf("port-forward to Pod %s/%s, behind Service %s: %w", s.Namespace, pod, s, err)
	case <-ctx.Done():
		stop()
		return "", nil, ctx.Err()
	}
	ports, err := fw.GetPorts()
	if err != nil || len(ports) == 0 {
		stop()
		return "", nil, fmt.Errorf("port-forward to Service %s: no local port: %w", s, err)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ports[0].Local))), stop, nil
}
