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
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// kubelet serves the portforward subresource of Pods as the API server and
// a kubelet do, for SPDY only: it refuses WebSockets, as an older cluster
// does, so that the tool falls back to SPDY as kubectl does. It forwards
// each connection to what dial connects to, and reports a dial's failure
// on the connection's error stream, as a kubelet whose Pod refuses the
// connection does.
type kubelet struct {
	dial func() (net.Conn, error)

	mu       sync.Mutex
	requests []string
}

func (k *kubelet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	k.requests = append(k.requests, r.Method+" "+r.URL.Path+" "+r.Header.Get("Upgrade"))
	k.mu.Unlock()
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "no WebSockets on this cluster", http.StatusBadRequest)
		return
	}
	if _, err := httpstream.Handshake(r, w, []string{"portforward.k8s.io"}); err != nil {
		return
	}
	streams := make(chan httpstream.Stream, 16)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s httpstream.Stream, replySent <-chan struct{}) error {
		go func() {
			<-replySent
			streams <- s
		}()
		return nil
	})
	if conn == nil {
		return
	}
	defer conn.Close() //nolint:errcheck
	// A request has an error stream and a data stream, which the client
	// opens in that order but which come here in either, as each waits for
	// its reply: a kubelet pairs them by the request's ID.
	type pair struct{ errStream, data httpstream.Stream }
	pairs := make(map[string]*pair)
	for {
		select {
		case s := <-streams:
			id := s.Headers().Get(corev1.PortForwardRequestIDHeader)
			p := pairs[id]
			if p == nil {
				p = &pair{}
				pairs[id] = p
			}
			switch s.Headers().Get(corev1.StreamType) {
			case corev1.StreamTypeError:
				p.errStream = s
			case corev1.StreamTypeData:
				p.data = s
			}
			if p.errStream != nil && p.data != nil {
				go k.forward(p.errStream, p.data)
				delete(pairs, id)
			}
		case <-conn.CloseChan():
			return
		}
	}
}

func (k *kubelet) forward(errStream, data httpstream.Stream) {
	defer data.Close()      //nolint:errcheck
	defer errStream.Close() //nolint:errcheck
	c, err := k.dial()
	if err != nil {
		_, _ = fmt.Fprintf(errStream, "error forwarding port 8080 to pod pmm-0, uid : %v", err)
		return
	}
	defer c.Close() //nolint:errcheck
	go func() { _, _ = io.Copy(c, data) }()
	_, _ = io.Copy(data, c)
}

// backend is the Service pmm/monitoring-service, and its ready Pod pmm-0.
func backend() []client.Object {
	str := func(s string) *string { return &s }
	port := func(n int32) *int32 { return &n }
	return []client.Object{
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "pmm", Name: "monitoring-service"},
			Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{
				{Name: "http", Port: 80, TargetPort: intstr.FromString("http")},
			}},
		},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "pmm", Name: "monitoring-service-a",
				Labels: map[string]string{discoveryv1.LabelServiceName: "monitoring-service"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Ports:       []discoveryv1.EndpointPort{{Name: str("http"), Port: port(8080)}},
			Endpoints: []discoveryv1.Endpoint{{
				Addresses: []string{"10.0.0.1"},
				TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "pmm", Name: "pmm-0"},
			}},
		},
	}
}

// monitoringService is port 80 of the Service of backend.
func monitoringService() service {
	return service{Namespace: "pmm", Name: "monitoring-service", Port: 80, host: "monitoring-service.pmm.svc.cluster.local"}
}

// dialTo returns a dial of the kubelet to addr.
func dialTo(t *testing.T, addr string) func() (net.Conn, error) {
	t.Helper()
	return func() (net.Conn, error) { return (&net.Dialer{}).DialContext(t.Context(), "tcp", addr) }
}

// TestPortForward forwards to a PMM server through a cluster that takes
// SPDY only.
func TestPortForward(t *testing.T) {
	t.Parallel()

	pmmServer := pmmVersionServer(t, "3.12.0")
	k := &kubelet{dial: dialTo(t, pmmServer.Listener.Addr().String())}
	apiServer := httptest.NewServer(k)
	t.Cleanup(apiServer.Close)

	c := v1test.NewClient(t, nil, backend()...)
	tun, err := portForward(t.Context(), &rest.Config{Host: apiServer.URL}, c, monitoringService())
	require.NoError(t, err)
	defer tun.stop()
	assert.Equal(t, "a port-forward to Pod pmm/pmm-0 port 8080, behind Service pmm/monitoring-service:80", tun.String())

	got, err := pmm.Version(t.Context(), pmm.Server{
		URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: "placeholder", Address: tun.addr,
	})
	require.NoError(t, err)
	assert.Equal(t, "3.12.0", got)
	k.mu.Lock()
	defer k.mu.Unlock()
	assert.Equal(t, []string{
		"GET /api/v1/namespaces/pmm/pods/pmm-0/portforward websocket",
		"POST /api/v1/namespaces/pmm/pods/pmm-0/portforward SPDY/3.1",
	}, k.requests, "WebSockets first, then SPDY, as kubectl",
	)
}

// TestPortForwardReportsThePodsRefusal reports why the Pod refused the
// connection, as the kubelet tells it, rather than a bare EOF. The local
// end of the tunnel either closes or resets the request's connection when
// the forwarder gives up, depending on timing, so both are accepted.
func TestPortForwardReportsThePodsRefusal(t *testing.T) {
	t.Parallel()

	// The Pod refuses the connection. A dial of a port just closed may not
	// be refused: a parallel test's server may listen on it already.
	refused := &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080},
		Err: os.NewSyscallError("connect", syscall.ECONNREFUSED),
	}
	apiServer := httptest.NewServer(&kubelet{dial: func() (net.Conn, error) { return nil, refused }})
	t.Cleanup(apiServer.Close)

	reach := pmmReach{
		ask: pmm.Version,
		forward: func(ctx context.Context, s service) (*tunnel, error) {
			return portForward(ctx, &rest.Config{Host: apiServer.URL}, v1test.NewClient(t, nil, backend()...), s)
		},
		resolves: neverResolves,
	}
	_, err := reach.version(t.Context(), pmm.Server{URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: "placeholder"})
	require.ErrorIs(t, err, pmm.ErrNoAnswer)
	// How the connection breaks, an EOF or a reset, and whether the
	// port-forward also reports its copy failing, depend on when the
	// port-forward closes it: before or after it reads the request, or
	// even before the request is sent. Whichever, the error says why the
	// Pod refused it.
	assert.Regexp(t, `^through a port-forward to Pod pmm/pmm-0 port 8080, behind Service pmm/monitoring-service:80: `+
		`GET http://monitoring-service\.pmm\.svc\.cluster\.local/v1/version: [^;]+; `+
		`the port-forward reported: (.+; )?an error occurred forwarding: error forwarding port 8080 to pod pmm-0, uid : `+
		`dial tcp 127\.0\.0\.1:8080: connect: connection refused; (.+; )?lost connection to pod$`, err.Error(),
	)
}

// TestPortForwardFails reports a port-forward the API server refuses with
// the Pod it was for.
func TestPortForwardFails(t *testing.T) {
	t.Parallel()

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `pods "pmm-0" is forbidden`, http.StatusForbidden)
	}))
	t.Cleanup(apiServer.Close)

	c := v1test.NewClient(t, nil, backend()...)
	_, err := portForward(t.Context(), &rest.Config{Host: apiServer.URL}, c, monitoringService())
	require.ErrorContains(t, err, "a port-forward to Pod pmm/pmm-0 port 8080, behind Service pmm/monitoring-service:80: error upgrading connection")
}

func TestReports(t *testing.T) {
	t.Parallel()

	var r reports
	assert.Empty(t, r.String())
	assert.Equal(t, "lost connection to pod", r.with(errors.New("lost connection to pod")).Error())

	n, err := fmt.Fprint(&r, "Unable to listen on port 0: boom\n\n")
	require.NoError(t, err)
	assert.Equal(t, len("Unable to listen on port 0: boom\n\n"), n)
	reportSink{&r}.Error(errors.New("connection refused"), "An error occurred forwarding", "localPort", 1)
	reportSink{&r}.Info(0, "not a failure")
	assert.Equal(t, "Unable to listen on port 0: boom; an error occurred forwarding: connection refused", r.String())
	assert.Equal(t, "stopped (Unable to listen on port 0: boom; an error occurred forwarding: connection refused)",
		r.with(errors.New("stopped")).Error(),
	)

	// Bounded: the first maxReports, each cut at maxReportLen bytes.
	var many reports
	for range maxReports + 3 {
		many.add(strings.Repeat("é", maxReportLen))
	}
	s := many.String()
	assert.True(t, strings.HasSuffix(s, "; and 3 more"), s)
	assert.Len(t, strings.Split(strings.TrimSuffix(s, "; and 3 more"), "; "), maxReports)
	assert.Less(t, len(s), (maxReportLen+8)*maxReports+20)
	assert.Contains(t, s, "é…", "cut on a whole character")
}
