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

//go:build e2e

package v1tov2_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/test/v1tov2/framework"
)

// pmmServerEnv is the variable of the pmm-client container that names the
// PMM server it reports to.
const pmmServerEnv = "PMM_AGENT_SERVER_ADDRESS"

// platform is what a v1 user of the installation relies on besides the
// databases: what each account may reach, and where PMM reports.
type platform struct {
	// access is, by account and namespace, whether the account may list
	// the databases of the namespace under v1.
	access map[string]map[string]bool
	// pmmServer is, by database, the PMM server it reports to under v1.
	pmmServer map[string]string
}

// recordPlatform records the platform of the installation under v1, and
// the system namespace's UID, which the migration must keep.
func recordPlatform(ctx context.Context, t *testing.T) *platform {
	t.Helper()
	p := &platform{access: map[string]map[string]bool{}, pmmServer: map[string]string{}}
	if installation.RBACPolicy != "" {
		for _, a := range installation.Accounts {
			api, err := framework.LoginV1(ctx, cluster, a.Username, a.Password)
			require.NoError(t, err, "log in to v1 as %s", a.Username)
			p.access[a.Username] = map[string]bool{}
			for _, ns := range installation.V1.DBNamespaces() {
				err := api.Do(ctx, http.MethodGet, "/v1/namespaces/"+ns+"/database-clusters", nil, nil)
				p.access[a.Username][ns] = err == nil
			}
			api.Close()
		}
		t.Logf("v1 access: %v", p.access)
	}
	for _, d := range installation.Databases {
		if d.MonitoringConfig == "" {
			continue
		}
		server, err := pmmServerOf(ctx, d)
		require.NoError(t, err)
		p.pmmServer[d.Key()] = server
	}
	return p
}

// check checks the platform under v2 is the one recorded under v1.
func (p *platform) check(ctx context.Context, t *testing.T) {
	t.Helper()
	if len(p.access) == 0 && len(p.pmmServer) == 0 {
		t.Skip("the installation has no RBAC, accounts or monitoring: the full profile has them")
	}
	for _, a := range installation.Accounts {
		want, ok := p.access[a.Username]
		if !ok {
			continue
		}
		api, err := openV2API(ctx, a.Username, a.Password)
		require.NoError(t, err, "%s logs in to v2 with the password of v1", a.Username)
		for ns, allowed := range want {
			code, err := api.get(ctx, "/v1/clusters/main/namespaces/"+ns+"/instances")
			require.NoError(t, err)
			assert.Equal(t, allowed, code == http.StatusOK, "%s lists the databases of %s: HTTP %d", a.Username, ns, code)
		}
		api.close()
	}
	for key, want := range p.pmmServer {
		d := installation.Database(key)
		in, err := framework.Get(ctx, cluster.Client, instanceGVK, d.Namespace, d.Name)
		require.NoError(t, err)
		dests, _, _ := unstructured.NestedSlice(in.Object, "spec", "monitoring", "destinations")
		if monitoringDropped {
			// Planned without monitoring (switchToV2): the Instance has none,
			// and no pod reports to PMM.
			assert.Empty(t, dests, "%s: the Instance is monitored, though planned without monitoring", key)
			_, err := pmmServerOf(ctx, d)
			require.Error(t, err, "%s: a pod still reports to PMM, though planned without monitoring", key)
			continue
		}
		assert.NotEmpty(t, dests, "%s: the Instance isn't monitored", key)
		got, err := pmmServerOf(ctx, d)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%s reports to another PMM server", key)
	}
}

// pmmServerOf returns the PMM server the pmm-client of a pod of d reports
// to.
func pmmServerOf(ctx context.Context, d *framework.Database) (string, error) {
	sel := client.MatchingLabels{"app.kubernetes.io/instance": d.Name}
	if d.Engine == framework.PostgreSQL {
		sel = client.MatchingLabels{"postgres-operator.crunchydata.com/cluster": d.Name}
	}
	var pods corev1.PodList
	if err := cluster.Client.List(ctx, &pods, client.InNamespace(d.Namespace), sel); err != nil {
		return "", err
	}
	for _, p := range pods.Items {
		for _, c := range p.Spec.Containers {
			if c.Name != "pmm-client" {
				continue
			}
			for _, e := range c.Env {
				if e.Name == pmmServerEnv {
					return e.Value, nil
				}
			}
		}
	}
	return "", fmt.Errorf("%s: no pod has a pmm-client container with %s", d.Key(), pmmServerEnv)
}

// v2API is a client of the v2 API server, through a port-forward.
type v2API struct {
	base    string
	token   string
	forward *exec.Cmd
}

var forwardingRe = regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`)

// openV2API logs in to the v2 API as user, with the password grant.
func openV2API(ctx context.Context, user, password string) (*v2API, error) {
	cmd := exec.CommandContext(ctx, "kubectl", "--context", cluster.Context, //nolint:gosec // the suite's cluster.
		"-n", framework.SystemNamespace, "port-forward", "svc/everest", ":8080",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("port-forward to the v2 API: %w", err)
	}
	a := &v2API{forward: cmd}
	port := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := forwardingRe.FindStringSubmatch(sc.Text()); m != nil {
				port <- m[1]
			}
		}
		close(port)
	}()
	select {
	case p, ok := <-port:
		if !ok {
			a.close()
			return nil, fmt.Errorf("port-forward to the v2 API exited")
		}
		a.base = "http://127.0.0.1:" + p
	case <-time.After(30 * time.Second):
		a.close()
		return nil, fmt.Errorf("port-forward to the v2 API: no port after 30s")
	}
	body, err := json.Marshal(map[string]string{"grant_type": "password", "username": user, "password": password})
	if err != nil {
		a.close()
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/v1/auth/token", bytes.NewReader(body))
	if err != nil {
		a.close()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.close()
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body.
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		a.close()
		return nil, fmt.Errorf("log in to v2 as %s: %s: %s", user, resp.Status, strings.TrimSpace(string(raw)))
	}
	var out struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // the OAuth 2.0 field name.
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		a.close()
		return nil, fmt.Errorf("decode the token of %s: %w", user, err)
	}
	a.token = out.AccessToken
	return a, nil
}

// get sends a GET and returns the status code of the answer.
func (a *v2API) get(ctx context.Context, path string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func (a *v2API) close() {
	if a.forward != nil && a.forward.Process != nil {
		_ = a.forward.Process.Kill()
		_ = a.forward.Wait()
	}
}
