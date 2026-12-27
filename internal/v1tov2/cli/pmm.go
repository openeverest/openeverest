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
	"net"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
)

// forwarder forwards a local port to a Service of the cluster, with c and
// the cluster's configuration.
type forwarder func(context.Context, service) (*tunnel, error)

// pmmReach is how the tool reaches PMM servers.
type pmmReach struct {
	// ask asks a server its version.
	ask func(context.Context, pmm.Server) (string, error)
	// forward forwards a local port to a Service of the cluster.
	forward forwarder
	// resolves reports whether host resolves where the tool runs.
	resolves func(ctx context.Context, host string) bool
}

// pmmReach returns how the tool reaches the PMM servers of env's cluster,
// read with c.
func (env *Env) pmmReach(c client.Reader) pmmReach {
	return pmmReach{
		ask: env.app.pmmVersion,
		forward: func(ctx context.Context, s service) (*tunnel, error) {
			cfg, err := env.app.restConfig(env.Options.kube())
			if err != nil {
				return nil, err
			}
			return env.app.portForward(ctx, cfg, c, s)
		},
		resolves: env.app.resolves,
	}
}

// resolves reports whether host resolves, within a second.
func resolves(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	return err == nil && len(addrs) > 0
}

// askPMMServers asks the PMM server of each MonitoringConfig a database of
// inv uses its version, with the API key of the MonitoringConfig's
// credentials Secret, and returns the answers by namespace/name of the
// MonitoringConfig. A server whose URL names a Service of the cluster
// (<name>.<namespace>.svc…), which usually resolves only there, is reached
// through a port-forward to the Service, as kubectl port-forward does. It
// reads the Secrets and writes nothing, to the cluster or to the servers. A
// server that doesn't answer gets the reason, which assess reports as a
// warning.
func askPMMServers(ctx context.Context, c client.Reader, inv *inventory.Inventory, reach pmmReach) map[string]assess.PMMServer {
	out := make(map[string]assess.PMMServer)
	for i := range inv.MonitoringConfigs {
		mc := &inv.MonitoringConfigs[i]
		if !slices.ContainsFunc(inv.Databases, func(db inventory.Database) bool {
			return db.Namespace == mc.Namespace && db.MonitoringConfigName == mc.Name
		}) {
			continue
		}
		key, err := pmmAPIKey(ctx, c, mc)
		if err != nil {
			out[mc.Key()] = assess.PMMServer{Error: err.Error()}
			continue
		}
		v, err := reach.version(ctx, pmm.Server{URL: mc.URL, APIKey: key, VerifyTLS: mc.VerifyTLS})
		if err != nil {
			out[mc.Key()] = assess.PMMServer{Error: err.Error()}
			continue
		}
		out[mc.Key()] = assess.PMMServer{Version: v}
	}
	return out
}

// pmmDeadline bounds reaching a server, the port-forward included.
const pmmDeadline = 2 * pmm.Timeout

// version asks s its version, within pmmDeadline. When its URL names a
// Service of the cluster that doesn't resolve here, it asks through a
// port-forward to the Service, unless the cluster has no such Service.
// When the name resolves here, as in a Pod of the cluster, it asks
// directly; if that gets no answer, the error says the name may resolve
// outside the cluster, as through a VPN's DNS.
func (r pmmReach) version(ctx context.Context, s pmm.Server) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, pmmDeadline)
	defer cancel()
	svc, ok := serviceOf(s.URL)
	if !ok {
		return r.ask(ctx, s)
	}
	if r.resolves(ctx, svc.host) {
		v, err := r.ask(ctx, s)
		if errors.Is(err, pmm.ErrNoAnswer) {
			err = fmt.Errorf("%w. %s names a Service of the cluster, but resolves where assess runs: "+
				"that is usually a VPN or a local DNS, and may lead outside the cluster. "+
				"Where the name doesn't resolve, assess port-forwards to the Service instead",
				err, svc.host,
			)
		}
		return v, err
	}
	v, err := r.askThrough(ctx, s, svc)
	if errors.Is(err, errNoService) {
		return r.ask(ctx, s) // a name like a Service's, of another cluster
	}
	return v, err
}

// askThrough asks s its version through a port-forward to Service svc. Its
// errors say which Pod it forwarded to, and what the port-forward reported.
func (r pmmReach) askThrough(ctx context.Context, s pmm.Server, svc service) (string, error) {
	t, err := r.forward(ctx, svc)
	switch {
	case errors.Is(err, errNoService):
		return "", err
	case err != nil:
		return "", fmt.Errorf("reach %s, in the cluster: %w", pmm.Redact(s.URL), err)
	}
	defer t.stop()
	s.Address = t.addr
	v, err := r.ask(ctx, s)
	if err == nil {
		return v, nil
	}
	if errors.Is(err, pmm.ErrNoAnswer) && t.reported != nil {
		if rep := t.reported(ctx); rep != "" {
			err = fmt.Errorf("%w; the port-forward reported: %s", err, rep)
		}
	}
	return "", fmt.Errorf("through %s: %w", t, err)
}

// pmmAPIKey reads the API key of the PMM server of mc.
func pmmAPIKey(ctx context.Context, c client.Reader, mc *inventory.MonitoringConfig) (string, error) {
	if mc.CredentialsSecretName == "" {
		return "", fmt.Errorf("no credentials Secret in MonitoringConfig %s", mc.Key())
	}
	var s corev1.Secret
	err := c.Get(ctx, client.ObjectKey{Namespace: mc.Namespace, Name: mc.CredentialsSecretName}, &s)
	switch {
	case apierrors.IsNotFound(err):
		return "", fmt.Errorf("the Secret of the PMM server's API key, %s/%s, doesn't exist", mc.Namespace, mc.CredentialsSecretName)
	case err != nil:
		return "", fmt.Errorf("read Secret %s/%s, of the PMM server's API key: %w", mc.Namespace, mc.CredentialsSecretName, err)
	}
	key := string(s.Data[inventory.MonitoringConfigAPIKey])
	if key == "" {
		return "", fmt.Errorf("the Secret of the PMM server's API key, %s/%s, has no %s", mc.Namespace, mc.CredentialsSecretName, inventory.MonitoringConfigAPIKey)
	}
	return key, nil
}
