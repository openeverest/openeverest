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
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-logr/logr"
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
// port of the Pod it goes to, as the Service's EndpointSlices give them. A
// headless Service's clients connect to its Pods on the port they name, as
// kubectl port-forward does: the Service's own port, whatever its
// targetPort.
func backendOf(ctx context.Context, c client.Reader, s service) (string, int32, error) {
	portName, headless, err := portOf(ctx, c, s)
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
			if headless {
				port = s.Port
			}
			return pod, port, nil
		}
	}
	return "", 0, fmt.Errorf("service %s/%s has no ready Pod behind port %d", s.Namespace, s.Name, s.Port)
}

// portOf returns the name of TCP port s.Port of Service s, and whether s is
// headless.
func portOf(ctx context.Context, c client.Reader, s service) (string, bool, error) {
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: s.Name}, &svc); err != nil {
		if apierrors.IsNotFound(err) {
			return "", false, fmt.Errorf("%w %s/%s", errNoService, s.Namespace, s.Name)
		}
		return "", false, fmt.Errorf("read Service %s/%s: %w", s.Namespace, s.Name, err)
	}
	for _, p := range svc.Spec.Ports {
		if p.Port == s.Port && (p.Protocol == "" || p.Protocol == corev1.ProtocolTCP) {
			return p.Name, svc.Spec.ClusterIP == corev1.ClusterIPNone, nil
		}
	}
	return "", false, fmt.Errorf("service %s/%s has no TCP port %d", s.Namespace, s.Name, s.Port)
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

// tunnel is a port-forward to a Pod behind a Service.
type tunnel struct {
	// addr is its local end, host:port.
	addr string
	// pod is the Pod it forwards to, namespace/name, and port the Pod's
	// port.
	pod  string
	port int32
	// svc is the Service the Pod is behind.
	svc service
	// stop stops it.
	stop func()
	// reported returns what it reported of its failures, "" if nothing.
	// The port-forward reports a connection's failure, such as the Pod
	// refusing it, after the connection breaks: reported waits up to
	// reportGrace for that, or until ctx is done.
	reported func(ctx context.Context) string
}

func (t *tunnel) String() string {
	return fmt.Sprintf("a port-forward to Pod %s port %d, behind Service %s", t.pod, t.port, t.svc)
}

// portForwardDialer returns the dialer of a port-forward to Pod
// namespace/pod: WebSockets first, then SPDY on clusters that don't take
// them, as kubectl.
//
//nolint:ireturn // the port-forward takes either dialer
func portForwardDialer(cfg *rest.Config, namespace, pod string) (httpstream.Dialer, error) {
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	u := cs.CoreV1().RESTClient().Post().Namespace(namespace).Resource("pods").Name(pod).SubResource("portforward").URL()
	transport, upgrader, err := spdy.RoundTripperFor(cfg)
	if err != nil {
		return nil, err
	}
	dialer := spdy.NewDialerForStreaming(upgrader, &http.Client{Transport: transport}, http.MethodPost, u)
	ws, err := portforward.NewSPDYOverWebsocketDialerForStreaming(u, cfg)
	if err != nil {
		return dialer, nil //nolint:nilerr // SPDY only, then
	}
	return portforward.NewFallbackDialerForStreaming(ws, dialer, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	}), nil
}

// reportGrace bounds how long a broken connection's report is waited for.
const reportGrace = time.Second

// portForward forwards a local port to port s.Port of Service s, as
// kubectl port-forward service/<name> does, until ctx is done or the
// tunnel is stopped. It changes nothing in the cluster.
func portForward(ctx context.Context, cfg *rest.Config, c client.Reader, s service) (*tunnel, error) {
	pod, port, err := backendOf(ctx, c, s)
	if err != nil {
		return nil, err
	}
	t := &tunnel{pod: s.Namespace + "/" + pod, port: port, svc: s}
	dialer, err := portForwardDialer(cfg, s.Namespace, pod)
	if err != nil {
		return nil, fmt.Errorf("port-forward to Service %s: %w", s, err)
	}
	// The port-forward writes some failures to its error output, and logs
	// the others, such as the Pod refusing a connection, with the logger
	// of its context (klog.FromContext): both go to the reports, not to
	// the tool's output.
	var rep reports
	fwCtx, stop := context.WithCancel(logr.NewContext(ctx, logr.New(reportSink{&rep})))
	ready := make(chan struct{})
	fw, err := portforward.NewOnAddressesForStreamingWithContext(fwCtx, dialer, []string{"127.0.0.1"},
		[]string{"0:" + strconv.Itoa(int(port))}, ready, io.Discard, &rep,
	)
	if err != nil {
		stop()
		return nil, fmt.Errorf("port-forward to Service %s: %w", s, err)
	}
	var ended error
	done := make(chan struct{})
	go func() {
		ended = fw.ForwardPorts()
		if ended == nil {
			ended = errors.New("stopped")
		}
		close(done)
	}()
	select {
	case <-ready:
	case <-done:
		stop()
		return nil, fmt.Errorf("%s: %w", t, rep.with(ended))
	case <-ctx.Done():
		stop()
		return nil, ctx.Err()
	}
	ports, err := fw.GetPorts()
	if err != nil || len(ports) == 0 {
		stop()
		return nil, fmt.Errorf("%s: no local port: %w", t, err)
	}
	t.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ports[0].Local)))
	t.stop = stop
	t.reported = func(ctx context.Context) string {
		timer := time.NewTimer(reportGrace)
		defer timer.Stop()
		select {
		case <-done:
			if s := rep.String(); s != "" {
				return s + "; " + ended.Error()
			}
			return ended.Error()
		case <-timer.C:
		case <-ctx.Done():
		}
		return rep.String()
	}
	return t, nil
}

const (
	// maxReports bounds the reports of a port-forward kept, and
	// maxReportLen the length of each.
	maxReports   = 5
	maxReportLen = 512
)

// reports is what a port-forward reports of its failures: its error
// output, and what it logs as errors. It keeps the first maxReports, each
// cut at maxReportLen bytes.
type reports struct {
	mu      sync.Mutex
	lines   []string
	dropped int
}

// Write takes each line of p as a report: the port-forward's error output.
func (r *reports) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(string(p), "\n") {
		r.add(line)
	}
	return len(p), nil
}

// String joins the reports, "" if there are none.
func (r *reports) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := strings.Join(r.lines, "; ")
	if r.dropped > 0 {
		s += fmt.Sprintf("; and %d more", r.dropped)
	}
	return s
}

func (r *reports) add(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if len(line) > maxReportLen {
		line = strings.ToValidUTF8(line[:maxReportLen], "") + "…"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == maxReports {
		r.dropped++
		return
	}
	r.lines = append(r.lines, line)
}

// with returns err, the error the port-forward ended with, with the
// reports.
func (r *reports) with(err error) error {
	if s := r.String(); s != "" {
		return fmt.Errorf("%w (%s)", err, s)
	}
	return err
}

// reportSink is the log of a port-forward: it adds the errors it logs to
// reports, and drops the rest.
type reportSink struct{ r *reports }

func (reportSink) Init(logr.RuntimeInfo)    {}
func (reportSink) Enabled(int) bool         { return false }
func (reportSink) Info(int, string, ...any) {}

//nolint:ireturn // logr.LogSink's
func (s reportSink) WithValues(...any) logr.LogSink { return s }

//nolint:ireturn // logr.LogSink's
func (s reportSink) WithName(string) logr.LogSink { return s }

func (s reportSink) Error(err error, msg string, _ ...any) {
	// "An error occurred forwarding" reads on in a sentence.
	if r, n := utf8.DecodeRuneInString(msg); n > 0 {
		msg = string(unicode.ToLower(r)) + msg[n:]
	}
	if err != nil {
		msg += ": " + err.Error()
	}
	s.r.add(msg)
}
