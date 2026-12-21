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
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
)

// forwarder forwards a local port to a Service of the cluster, with c and
// the cluster's configuration.
type forwarder func(context.Context, service) (addr string, stop func(), err error)

// forwarder returns the forwarder of env's cluster.
func (env *Env) forwarder(c client.Reader) forwarder {
	return func(ctx context.Context, s service) (string, func(), error) {
		cfg, err := env.app.restConfig(env.Options.kube())
		if err != nil {
			return "", nil, err
		}
		return env.app.portForward(ctx, cfg, c, s)
	}
}

// askPMMServers asks the PMM server of each MonitoringConfig a database of
// inv uses its version, with the API key of the MonitoringConfig's
// credentials Secret, and returns the answers by namespace/name of the
// MonitoringConfig. A server whose URL names a Service of the cluster
// (<name>.<namespace>.svc…), which resolves only there, is reached through
// a port-forward to the Service, as kubectl port-forward does. It reads the
// Secrets and writes nothing, to the cluster or to the servers. A server
// that doesn't answer gets the reason, which assess reports as a warning.
func askPMMServers(ctx context.Context, c client.Reader, inv *inventory.Inventory,
	ask func(context.Context, pmm.Server) (string, error), forward forwarder,
) map[string]assess.PMMServer {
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
		v, err := askPMMServer(ctx, pmm.Server{URL: mc.URL, APIKey: key, VerifyTLS: mc.VerifyTLS}, ask, forward)
		if err != nil {
			out[mc.Key()] = assess.PMMServer{Error: err.Error()}
			continue
		}
		out[mc.Key()] = assess.PMMServer{Version: v}
	}
	return out
}

// askPMMServer asks s its version, through a port-forward when its URL
// names a Service of the cluster.
func askPMMServer(ctx context.Context, s pmm.Server,
	ask func(context.Context, pmm.Server) (string, error), forward forwarder,
) (string, error) {
	svc, ok := serviceOf(s.URL)
	if !ok {
		return ask(ctx, s)
	}
	addr, stop, err := forward(ctx, svc)
	if err != nil {
		return "", fmt.Errorf("reach %s, in the cluster: %w", s.URL, err)
	}
	defer stop()
	s.Address = addr
	return ask(ctx, s)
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
