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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// monitoredPXC is ready with its PXC database monitored with MonitoringConfig
// mig-pmm of the PMM server at url, set up as v1 1.17 sets it up whatever
// the server: a PMM 3 client with a PMM 3 token. The MonitoringConfig's
// Secret has an apiKey when withKey is set.
func monitoredPXC(t *testing.T, url string, withKey bool) []client.Object {
	t.Helper()
	return monitored(t, ready(t), url, withKey)
}

// monitored is objs with their PXC database monitored as monitoredPXC
// says.
func monitored(t *testing.T, objs []client.Object, url string, withKey bool) []client.Object {
	t.Helper()
	for _, o := range objs {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		switch {
		case u.GetKind() == "DatabaseCluster" && u.GetName() == "mig-pxc":
			require.NoError(t, unstructured.SetNestedField(u.Object, "mig-pmm", "spec", "monitoring", "monitoringConfigName"))
		case u.GetKind() == "PerconaXtraDBCluster" && u.GetName() == "mig-pxc":
			require.NoError(t, unstructured.SetNestedField(u.Object, true, "spec", "pmm", "enabled"))
			require.NoError(t, unstructured.SetNestedField(u.Object, "percona/pmm-client:3", "spec", "pmm", "image"))
		case u.GetKind() == "MonitoringConfig" && u.GetName() == "mig-pmm":
			require.NoError(t, unstructured.SetNestedField(u.Object, url, "spec", "pmm", "url"))
		}
	}
	keys := []string{"username"}
	if withKey {
		keys = append(keys, inventory.MonitoringConfigAPIKey)
	}
	// The users Secret holds the PMM token: it replaces the fixtures'.
	objs = slices.DeleteFunc(objs, func(o client.Object) bool {
		_, ok := o.(*corev1.Secret)
		return ok && o.GetName() == "everest-secrets-mig-pxc"
	})
	return append(objs,
		v1test.NewSecret(v1test.DBNamespace, "everest-secrets-mig-pxc", "pmmservertoken"),
		v1test.NewSecret(v1test.DBNamespace, "mig-pmm", keys...),
	)
}

// pmmVersionServer answers GET /v1/version with version, to the API key of
// v1test.NewSecret only.
func pmmVersionServer(t *testing.T, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/version" || r.Header.Get("Authorization") != "Bearer placeholder" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"version":"` + version + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAssessAsksThePMMServer runs assess against PMM servers that answer
// with their version, and one that isn't there.
func TestAssessAsksThePMMServer(t *testing.T) {
	t.Parallel()

	// down accepts connections and drops them without an answer. It stays
	// up, holding its port: a closed server's port can be handed to one of
	// the version servers below, which then answers in its place.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if h, ok := w.(http.Hijacker); ok {
			if conn, _, err := h.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	t.Cleanup(down.Close)
	inCluster := pmmVersionServer(t, "3.5.0")
	testCases := []struct {
		name        string
		url         string
		forwardTo   string
		wantCode    assess.Code
		wantBlocked bool
		wantServer  assess.PMMServer
	}{
		{
			name:        "PMM 2",
			url:         pmmVersionServer(t, "2.44.1").URL,
			wantCode:    assess.PMM2Monitoring,
			wantBlocked: true,
			wantServer:  assess.PMMServer{Version: "2.44.1"},
		},
		{
			name:       "PMM 3",
			url:        pmmVersionServer(t, "3.4.1").URL,
			wantServer: assess.PMMServer{Version: "3.4.1"},
		},
		{
			name:       "PMM 3, in the cluster",
			url:        "http://monitoring-service.pmm.svc.cluster.local",
			forwardTo:  strings.TrimPrefix(inCluster.URL, "http://"),
			wantServer: assess.PMMServer{Version: "3.5.0"},
		},
		{
			name:     "unreachable",
			url:      down.URL,
			wantCode: assess.PMMVersionUnknown,
		},
		{
			name:     "in the cluster, without a port-forward",
			url:      "https://monitoring-service.pmm.svc",
			wantCode: assess.PMMVersionUnknown,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")
			a := assessApp(t, monitoredPXC(t, tc.url, true), interceptor.Funcs{})
			a.pmmVersion = pmm.Version
			a.restConfig = func(kube.Options) (*rest.Config, error) { return &rest.Config{}, nil }
			if tc.forwardTo != "" {
				a.portForward = func(_ context.Context, _ *rest.Config, _ client.Reader, s service) (*tunnel, error) {
					want := service{Namespace: "pmm", Name: "monitoring-service", Port: 80, host: "monitoring-service.pmm.svc.cluster.local"}
					assert.Equal(t, want, s)
					return &tunnel{addr: tc.forwardTo, stop: func() {}}, nil
				}
			}
			// monitoring-pmm 0.1.2 takes PMM 3 monitoring over: only PMM 2
			// monitoring blocks.
			_, _, err := run(t, a, append([]string{"assess", "--workdir", workdir}, fixtureSources()...)...)
			if tc.wantBlocked {
				require.ErrorIs(t, err, report.ErrBlocked)
			} else {
				require.NoError(t, err)
			}

			var payload assess.Assessment
			_, err = report.Read(workdir, "assess", v1Cluster(), &payload)
			require.NoError(t, err)
			server := payload.PMMServers["everest/mig-pmm"]
			if tc.wantServer.Version != "" {
				assert.Equal(t, tc.wantServer, server)
			} else {
				assert.NotEmpty(t, server.Error)
			}
			var codes []assess.Code
			for _, d := range payload.Databases {
				for _, f := range d.Findings {
					if f.Code == assess.PMM2Monitoring || f.Code == assess.PMMVersionUnknown {
						codes = append(codes, f.Code)
					}
				}
			}
			if tc.wantCode == "" {
				assert.Empty(t, codes)
			} else {
				assert.Equal(t, []assess.Code{tc.wantCode}, codes)
			}
		})
	}
}

func TestAskPMMServers(t *testing.T) {
	t.Parallel()

	var asked []pmm.Server
	ask := func(_ context.Context, s pmm.Server) (string, error) {
		asked = append(asked, s)
		return "3.4.1", nil
	}
	discover := func(t *testing.T, objs []client.Object) (client.Reader, *inventory.Inventory) {
		t.Helper()
		c := v1test.NewClient(t, nil, objs...)
		inv, err := inventory.Discover(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName)
		require.NoError(t, err)
		return c, inv
	}

	c, inv := discover(t, monitoredPXC(t, "https://pmm.example.com/", true))
	got := askPMMServers(t.Context(), c, inv, pmmReach{ask: ask, forward: noForward, resolves: neverResolves})
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": {Version: "3.4.1"}}, got)
	assert.Equal(t, []pmm.Server{{URL: "https://pmm.example.com/", APIKey: "placeholder", VerifyTLS: true}}, asked)

	asked = nil
	c, inv = discover(t, monitoredPXC(t, "https://pmm.example.com", false))
	got = askPMMServers(t.Context(), c, inv, pmmReach{ask: ask, forward: noForward, resolves: neverResolves})
	noKey := assess.PMMServer{Error: "the Secret of the PMM server's API key, everest/mig-pmm, has no apiKey"}
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": noKey}, got)
	assert.Empty(t, asked, "no server is asked without an API key")

	c, inv = discover(t, v1test.Installation(t))
	assert.Empty(t, askPMMServers(t.Context(), c, inv, pmmReach{ask: ask, forward: noForward, resolves: neverResolves}), "a MonitoringConfig no database uses isn't asked")
	assert.Empty(t, asked)

	objs := monitoredPXC(t, "https://pmm.example.com", true)
	objs = objs[:len(objs)-1]
	c, inv = discover(t, objs)
	noSecret := assess.PMMServer{Error: "the Secret of the PMM server's API key, everest/mig-pmm, doesn't exist"}
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": noSecret}, askPMMServers(t.Context(), c, inv, pmmReach{ask: ask, forward: noForward, resolves: neverResolves}))
}

// neverResolves resolves no host name.
func neverResolves(context.Context, string) bool { return false }

// noForward is the forwarder of tests whose PMM servers are outside the
// cluster.
func noForward(context.Context, service) (*tunnel, error) {
	return nil, errors.New("no port-forward in this test")
}

func TestServiceOf(t *testing.T) {
	t.Parallel()

	svc := func(ns, name string, port int32, host string) service {
		return service{Namespace: ns, Name: name, Port: port, host: host}
	}
	testCases := map[string]struct {
		want service
		ok   bool
	}{
		"https://monitoring-service.pmm.svc.cluster.local": {
			want: svc("pmm", "monitoring-service", 443, "monitoring-service.pmm.svc.cluster.local"), ok: true,
		},
		"https://monitoring-service.pmm.svc": {want: svc("pmm", "monitoring-service", 443, "monitoring-service.pmm.svc"), ok: true},
		"http://pmm.monitoring.svc.k8s.example:8080/": {
			want: svc("monitoring", "pmm", 8080, "pmm.monitoring.svc.k8s.example"), ok: true,
		},
		"http://PMM.Monitoring.svc.cluster.local.": {want: svc("monitoring", "pmm", 80, "pmm.monitoring.svc.cluster.local"), ok: true},
		"https://pmm.example.com":                  {},
		"https://10.0.0.1":                         {},
		"https://pmm.svc":                          {},
		"https://monitoring-service.pmm":           {},
		"https://1pmm.monitoring.svc":              {},
		"https://pmm.mon_itoring.svc":              {},
		"https://pmm.monitoring.svc.ex_ample.com":  {},
		"ftp://pmm.monitoring.svc":                 {},
		"https://pmm.monitoring.svc:http":          {},
		"://":                                      {},
	}
	for raw, tc := range testCases {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			got, ok := serviceOf(raw)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestBackendOf(t *testing.T) {
	t.Parallel()

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "pmm", Name: "monitoring-service"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{
			{Name: "http", Port: 80, TargetPort: intstr.FromString("http")},
			{Name: "https", Port: 443, TargetPort: intstr.FromString("https")},
		}},
	}
	headless := svc.DeepCopy()
	headless.Spec.ClusterIP = corev1.ClusterIPNone
	str := func(s string) *string { return &s }
	port := func(n int32) *int32 { return &n }
	ready := func(b bool) *bool { return &b }
	slice := func(sliceName string, endpoints ...discoveryv1.Endpoint) *discoveryv1.EndpointSlice {
		return &discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "pmm", Name: sliceName,
				Labels: map[string]string{discoveryv1.LabelServiceName: "monitoring-service"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Ports: []discoveryv1.EndpointPort{
				{Name: str("http"), Port: port(8080)},
				{Name: str("https"), Port: port(8443)},
			},
			Endpoints: endpoints,
		}
	}
	podEndpoint := func(pod string, isReady bool) discoveryv1.Endpoint {
		return discoveryv1.Endpoint{
			Addresses:  []string{"10.0.0.1"},
			Conditions: discoveryv1.EndpointConditions{Ready: ready(isReady)},
			TargetRef:  &corev1.ObjectReference{Kind: "Pod", Namespace: "pmm", Name: pod},
		}
	}
	testCases := []struct {
		name     string
		objs     []client.Object
		port     int32
		wantPod  string
		wantPort int32
		wantErr  string
	}{
		{
			name: "HTTPS", port: 443, wantPod: "pmm-0", wantPort: 8443,
			objs: []client.Object{svc, slice("a", podEndpoint("pmm-1", false)), slice("b", podEndpoint("pmm-0", true))},
		},
		{
			name: "HTTP", port: 80, wantPod: "pmm-0", wantPort: 8080,
			objs: []client.Object{svc, slice("a", podEndpoint("pmm-0", true))},
		},
		{name: "no Service", port: 443, wantErr: "no Service pmm/monitoring-service"},
		{
			name: "no such port", port: 8443, wantErr: "service pmm/monitoring-service has no TCP port 8443",
			objs: []client.Object{svc, slice("a", podEndpoint("pmm-0", true))},
		},
		{
			name: "no ready Pod", port: 443, wantErr: "service pmm/monitoring-service has no ready Pod behind port 443",
			objs: []client.Object{svc, slice("a", podEndpoint("pmm-0", false))},
		},
		{
			// Its clients connect to the Pods on the port they name, as
			// kubectl port-forward does, whatever the targetPort.
			name: "headless", port: 443, wantPod: "pmm-0", wantPort: 443,
			objs: []client.Object{headless, slice("a", podEndpoint("pmm-0", true))},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The fake client sets the resourceVersion of the objects it
			// gets: each subtest gets its own.
			objs := make([]client.Object, 0, len(tc.objs))
			for _, o := range tc.objs {
				objs = append(objs, o.DeepCopyObject().(client.Object)) //nolint:forcetypeassert // a copy of one
			}
			c := v1test.NewClient(t, nil, objs...)
			pod, port, err := backendOf(t.Context(), c, service{Namespace: "pmm", Name: "monitoring-service", Port: tc.port})
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPod, pod)
			assert.Equal(t, tc.wantPort, port)
		})
	}
}

func TestAskPMMServerInTheCluster(t *testing.T) {
	t.Parallel()

	srv := pmmVersionServer(t, "3.5.0")
	stopped := false
	forward := func(_ context.Context, s service) (*tunnel, error) {
		assert.Equal(t, service{Namespace: "pmm", Name: "monitoring-service", Port: 80, host: "monitoring-service.pmm.svc.cluster.local"}, s)
		return &tunnel{addr: strings.TrimPrefix(srv.URL, "http://"), stop: func() { stopped = true }}, nil
	}
	s := pmm.Server{URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: "placeholder"}
	got, err := pmmReach{ask: pmm.Version, forward: forward, resolves: neverResolves}.version(t.Context(), s)
	require.NoError(t, err)
	assert.Equal(t, "3.5.0", got)
	assert.True(t, stopped, "the port-forward is stopped")

	_, err = pmmReach{ask: pmm.Version, forward: noForward, resolves: neverResolves}.version(t.Context(), s)
	require.EqualError(t, err, "reach http://monitoring-service.pmm.svc.cluster.local, in the cluster: no port-forward in this test")

	withPassword := pmm.Server{URL: "http://admin:s3cret@monitoring-service.pmm.svc", APIKey: "placeholder"} //nolint:gosec // a test URL
	_, err = pmmReach{ask: pmm.Version, forward: noForward, resolves: neverResolves}.version(t.Context(), withPassword)
	require.EqualError(t, err, "reach http://admin:xxxxx@monitoring-service.pmm.svc, in the cluster: no port-forward in this test")
}

// TestAskPMMServerDirectly asks a server whose URL looks like a Service's
// directly, when the name resolves where the tool runs, as in a Pod, or when
// the cluster has no such Service.
func TestAskPMMServerDirectly(t *testing.T) {
	t.Parallel()

	s := pmm.Server{URL: "https://monitoring-service.pmm.svc.cluster.local", APIKey: "placeholder"}
	var asked []pmm.Server
	ask := func(_ context.Context, s pmm.Server) (string, error) {
		asked = append(asked, s)
		return "3.5.0", nil
	}
	resolvesIt := func(_ context.Context, host string) bool {
		assert.Equal(t, "monitoring-service.pmm.svc.cluster.local", host)
		return true
	}
	forwarded := false
	forward := func(context.Context, service) (*tunnel, error) {
		forwarded = true
		return nil, fmt.Errorf("%w pmm/monitoring-service", errNoService)
	}

	_, err := pmmReach{ask: ask, forward: forward, resolves: resolvesIt}.version(t.Context(), s)
	require.NoError(t, err)
	assert.False(t, forwarded, "a name that resolves is asked directly")

	_, err = pmmReach{ask: ask, forward: forward, resolves: neverResolves}.version(t.Context(), s)
	require.NoError(t, err)
	assert.True(t, forwarded)
	assert.Equal(t, []pmm.Server{s, s}, asked, "both asked directly, without an Address")
}

// hangUp listens for connections and closes each on its request, as a
// port-forward whose Pod refuses it, or a proxy that can't reach the
// server, does: the client gets EOF. It returns the address.
func hangUp(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			// Hang up on the request, read whole: a close with unread
			// data would be a reset, not EOF.
			_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, _ = io.Copy(io.Discard, conn)
			_ = conn.Close()
		}
	}()
	return l.Addr().String()
}

// hangUpError is the error of a server that hangs up: EOF, and no answer.
type hangUpError struct{}

func (hangUpError) Error() string        { return "EOF" }
func (hangUpError) Is(target error) bool { return target == pmm.ErrNoAnswer }

// TestAskPMMServerDirectlySaysWhy asks a server whose Service name resolves
// here directly, and, when that gets no answer, says the name may resolve
// outside the cluster, as a VPN's DNS makes it: it doesn't port-forward.
func TestAskPMMServerDirectlySaysWhy(t *testing.T) {
	t.Parallel()

	s := pmm.Server{URL: "http://monitoring-service.pmm.svc.cluster.local", APIKey: "placeholder"}
	resolvesIt := func(context.Context, string) bool { return true }
	// ask asks directly as the direct answer says, nil for the server's
	// version.
	ask := func(direct error) func(context.Context, pmm.Server) (string, error) {
		return func(_ context.Context, s pmm.Server) (string, error) {
			if direct != nil {
				return "", fmt.Errorf("GET %s/v1/version, directly to 198.18.0.12:80: %w", s.URL, direct)
			}
			return "3.12.0", nil
		}
	}
	var forwarded bool
	forward := func(context.Context, service) (*tunnel, error) {
		forwarded = true
		return nil, errors.New("no port-forward in this test")
	}

	got, err := pmmReach{ask: ask(nil), forward: forward, resolves: resolvesIt}.version(t.Context(), s)
	require.NoError(t, err)
	assert.Equal(t, "3.12.0", got)

	_, err = pmmReach{ask: ask(hangUpError{}), forward: forward, resolves: resolvesIt}.version(t.Context(), s)
	require.ErrorIs(t, err, pmm.ErrNoAnswer)
	require.EqualError(t, err, "GET http://monitoring-service.pmm.svc.cluster.local/v1/version, directly to 198.18.0.12:80: EOF. "+
		"monitoring-service.pmm.svc.cluster.local names a Service of the cluster, but resolves where assess runs: "+
		"that is usually a VPN or a local DNS, and may lead outside the cluster. "+
		"Where the name doesn't resolve, assess port-forwards to the Service instead",
	)

	// A server that answers, wrongly, is the one the name leads to.
	_, err = pmmReach{ask: ask(errors.New("401 Unauthorized")), forward: forward, resolves: resolvesIt}.version(t.Context(), s)
	require.EqualError(t, err, "GET http://monitoring-service.pmm.svc.cluster.local/v1/version, directly to 198.18.0.12:80: 401 Unauthorized")
	assert.False(t, forwarded, "a name that resolves is asked directly only")
}

// TestAskPMMServerThroughABrokenPortForward reports which Pod the
// port-forward goes to, and what it reported, when the server doesn't
// answer through it, rather than a bare EOF.
func TestAskPMMServerThroughABrokenPortForward(t *testing.T) {
	t.Parallel()

	refusing := hangUp(t)
	s := pmm.Server{URL: "https://admin:s3cret@monitoring-service.pmm.svc", APIKey: "placeholder"} //nolint:gosec // a test URL
	var asked bool
	forward := func(_ context.Context, svc service) (*tunnel, error) {
		return &tunnel{
			addr: refusing, pod: "pmm/pmm-0", port: 8443, svc: svc, stop: func() {},
			reported: func(context.Context) string {
				asked = true
				return "lost connection to pod"
			},
		}, nil
	}
	_, err := pmmReach{ask: pmm.Version, forward: forward, resolves: neverResolves}.version(t.Context(), s)
	require.EqualError(t, err, "through a port-forward to Pod pmm/pmm-0 port 8443, behind Service pmm/monitoring-service:443: "+
		"GET https://admin:xxxxx@monitoring-service.pmm.svc/v1/version: EOF; the port-forward reported: lost connection to pod",
	)
	assert.True(t, asked)

	// A server that answers, wrongly, through the port-forward is not the
	// port-forward's failure.
	asked = false
	wrong := pmmVersionServer(t, "3.12.0")
	forward = func(_ context.Context, svc service) (*tunnel, error) {
		return &tunnel{
			addr: wrong.Listener.Addr().String(), pod: "pmm/pmm-0", port: 8080, svc: svc, stop: func() {},
			reported: func(context.Context) string { asked = true; return "nothing" },
		}, nil
	}
	_, err = pmmReach{ask: pmm.Version, forward: forward, resolves: neverResolves}.version(t.Context(),
		pmm.Server{URL: "http://monitoring-service.pmm.svc", APIKey: "wrong"},
	)
	require.EqualError(t, err, "through a port-forward to Pod pmm/pmm-0 port 8080, behind Service pmm/monitoring-service:80: "+
		"GET http://monitoring-service.pmm.svc/v1/version: 400 Bad Request",
	)
	assert.False(t, asked)
}

// TestAskPMMServerGivesUp bounds the port-forward and the request with
// pmmDeadline.
func TestAskPMMServerGivesUp(t *testing.T) {
	t.Parallel()

	s := pmm.Server{URL: "https://monitoring-service.pmm.svc", APIKey: "placeholder"}
	start := time.Now()
	forward := func(ctx context.Context, _ service) (*tunnel, error) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "the port-forward has a deadline")
		assert.WithinDuration(t, start.Add(pmmDeadline), deadline, time.Second)
		return nil, errors.New("hangs")
	}
	_, err := pmmReach{ask: pmm.Version, forward: forward, resolves: neverResolves}.version(t.Context(), s)
	require.ErrorContains(t, err, "hangs")

	// A deadline of the caller's that comes first holds.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	hang := func(ctx context.Context, _ service) (*tunnel, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, err = pmmReach{ask: pmm.Version, forward: hang, resolves: neverResolves}.version(ctx, s)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// TestAssessChecksTheAPI reports what of the cluster's API is broken
// already, as warnings, and why it couldn't check, in the table and the
// JSON.
func TestAssessChecksTheAPI(t *testing.T) {
	t.Parallel()

	stale := &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
		{Group: "stale.example.com", Version: "v1"}: errors.New("stale GroupVersion discovery"),
	}}
	testCases := []struct {
		name      string
		discover  func(*rest.Config) (func() error, error)
		wantCodes []assess.Code
		wantError string
	}{
		{
			name:      "a group whose discovery fails",
			discover:  func(*rest.Config) (func() error, error) { return func() error { return stale }, nil },
			wantCodes: []assess.Code{assess.APIGroupDiscoveryFailed},
		},
		{
			name:      "no discovery",
			discover:  func(*rest.Config) (func() error, error) { return nil, errors.New("no discovery") },
			wantError: "no discovery",
			wantCodes: []assess.Code{assess.APIHealthUnchecked},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")
			a := assessApp(t, ready(t), interceptor.Funcs{})
			a.discover = tc.discover
			stdout, _, err := run(t, a, append([]string{"assess", "--workdir", workdir}, fixtureSources()...)...)
			require.NoError(t, err, "warnings don't block")
			for _, c := range tc.wantCodes {
				assert.Contains(t, stdout, "warning  "+string(c)+": ", "the table says so too")
			}

			var payload assess.Assessment
			_, err = report.Read(workdir, "assess", v1Cluster(), &payload)
			require.NoError(t, err)
			require.NotNil(t, payload.APIHealth)
			assert.Equal(t, tc.wantError, payload.APIHealth.Error)
			got := make([]assess.Code, 0, len(payload.Findings))
			for _, f := range payload.Findings {
				got = append(got, f.Code)
			}
			assert.Equal(t, tc.wantCodes, got)
		})
	}
}
