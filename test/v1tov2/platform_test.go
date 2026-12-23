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
	"slices"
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
	// access is, by account, what it may reach under v1.
	access map[string]access
	// pmmServer is, by database, the PMM server it reports to under v1.
	pmmServer map[string]string
}

// access is what an account may reach through an API: by database
// namespace, whether it lists the namespace, and the databases it lists
// there; by database, the status code of reading it and of reading its
// credentials, and whether it sees any of its backups. v1 answers a list
// of backups it may not see with none, and v2 with 403: both hide them.
type access struct {
	Namespaces  map[string]bool     `json:"namespaces"`
	Databases   map[string][]string `json:"databases"`
	Read        map[string]int      `json:"read"`
	Backups     map[string]bool     `json:"backups"`
	Credentials map[string]int      `json:"credentials"`
}

// accessPaths are the paths of an API that access measures, each a format
// of the namespace and, but for the first two, the database's name.
type accessPaths struct {
	namespaces, databases, read, backups, credentials string
}

//nolint:gochecknoglobals // read-only.
var (
	// v1Paths are v1's, whose RBAC resources are namespaces,
	// database-clusters, database-cluster-backups and
	// database-cluster-credentials.
	v1Paths = accessPaths{ //nolint:gosec // paths, not credentials.
		namespaces:  "/v1/namespaces",
		databases:   "/v1/namespaces/%s/database-clusters",
		read:        "/v1/namespaces/%s/database-clusters/%s",
		backups:     "/v1/namespaces/%s/database-clusters/%s/backups",
		credentials: "/v1/namespaces/%s/database-clusters/%s/credentials",
	}
	// v2Paths are v2's, whose resources the migration translates them to:
	// namespaces, instances, backups and instances' read-connection.
	v2Paths = accessPaths{ //nolint:gosec // paths, not credentials.
		namespaces:  "/v1/clusters/main/namespaces",
		databases:   "/v1/clusters/main/namespaces/%s/instances",
		read:        "/v1/clusters/main/namespaces/%s/instances/%s",
		backups:     "/v1/clusters/main/namespaces/%s/instances/%s/backups",
		credentials: "/v1/clusters/main/namespaces/%s/instances/%s/connection",
	}
)

// measureAccess measures, with get, what an account may reach through the
// API of paths.
func measureAccess(ctx context.Context, get func(ctx context.Context, path string, out any) (int, error), paths accessPaths) (access, error) {
	a := access{
		Namespaces: map[string]bool{}, Databases: map[string][]string{},
		Read: map[string]int{}, Backups: map[string]bool{}, Credentials: map[string]int{},
	}
	type list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"items"`
	}
	var namespaces []string
	if _, err := get(ctx, paths.namespaces, &namespaces); err != nil {
		return a, err
	}
	for _, ns := range installation.V1.DBNamespaces() {
		a.Namespaces[ns] = slices.Contains(namespaces, ns)
		var dbs list
		if _, err := get(ctx, fmt.Sprintf(paths.databases, ns), &dbs); err != nil {
			return a, err
		}
		names := []string{}
		for _, it := range dbs.Items {
			names = append(names, it.Metadata.Name)
		}
		slices.Sort(names)
		a.Databases[ns] = names
	}
	for _, d := range installation.Databases {
		for path, codes := range map[string]map[string]int{paths.read: a.Read, paths.credentials: a.Credentials} {
			code, err := get(ctx, fmt.Sprintf(path, d.Namespace, d.Name), nil)
			if err != nil {
				return a, err
			}
			codes[d.Key()] = code
		}
		var backups list
		code, err := get(ctx, fmt.Sprintf(paths.backups, d.Namespace, d.Name), &backups)
		if err != nil {
			return a, err
		}
		a.Backups[d.Key()] = code == http.StatusOK && len(backups.Items) > 0
	}
	return a, nil
}

// checkTeamAccess checks that, under v1, the policy of the installation
// lets TeamUser reach TeamNamespace's databases and refuses it the
// others: the comparison with v2 would otherwise prove nothing.
func checkTeamAccess(t *testing.T, a access) {
	t.Helper()
	for _, d := range installation.Databases {
		want := http.StatusForbidden
		if d.Namespace == framework.TeamNamespace {
			want = http.StatusOK
			assert.Contains(t, a.Databases[d.Namespace], d.Name, "v1 lists %s to %s", d.Key(), framework.TeamUser)
		} else {
			assert.NotContains(t, a.Databases[d.Namespace], d.Name, "v1 lists %s to %s", d.Key(), framework.TeamUser)
		}
		assert.Equal(t, want, a.Read[d.Key()], "v1: %s reads %s", framework.TeamUser, d.Key())
		assert.Equal(t, want == http.StatusOK, a.Backups[d.Key()], "v1: %s sees backups of %s", framework.TeamUser, d.Key())
		assert.Equal(t, want, a.Credentials[d.Key()], "v1: %s reads the credentials of %s", framework.TeamUser, d.Key())
	}
}

// accounts are the installation's accounts, admin's first.
func accounts() []framework.Account {
	return append([]framework.Account{{Username: "admin", Password: framework.AdminPassword}}, installation.Accounts...)
}

// recordPlatform records the platform of the installation under v1.
func recordPlatform(ctx context.Context, t *testing.T) *platform {
	t.Helper()
	p := &platform{access: map[string]access{}, pmmServer: map[string]string{}}
	for _, a := range accounts() {
		api, err := framework.LoginV1(ctx, cluster, a.Username, a.Password)
		require.NoError(t, err, "log in to v1 as %s", a.Username)
		got, err := measureAccess(ctx, func(ctx context.Context, path string, out any) (int, error) {
			return api.Get(ctx, path, out)
		}, v1Paths)
		api.Close()
		require.NoError(t, err, "what %s reaches under v1", a.Username)
		t.Logf("v1 access of %s: %+v", a.Username, got)
		p.access[a.Username] = got
	}
	if installation.RBACPolicy != "" {
		require.Contains(t, p.access, framework.TeamUser, "the installation's policy is for %s", framework.TeamUser)
		checkTeamAccess(t, p.access[framework.TeamUser])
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

// check checks the platform under v2 is the one recorded under v1: each
// account reaches what it did, with the policy translated.
func (p *platform) check(ctx context.Context, t *testing.T) {
	t.Helper()
	for _, a := range accounts() {
		want, ok := p.access[a.Username]
		if !ok {
			continue
		}
		api, err := openV2API(ctx, a.Username, a.Password)
		require.NoError(t, err, "%s logs in to v2 with the password of v1", a.Username)
		got, err := measureAccess(ctx, func(ctx context.Context, path string, out any) (int, error) {
			return framework.GetJSON(ctx, api.base+path, api.token, out)
		}, v2Paths)
		api.close()
		require.NoError(t, err, "what %s reaches under v2", a.Username)
		t.Logf("v2 access of %s: %+v", a.Username, got)
		assert.Equal(t, want, got, "%s reaches under v2 what it did under v1: namespaces and the databases listed in each, "+
			"and by database the status codes of reading it and its credentials, and whether it sees its backups", a.Username)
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

func (a *v2API) close() {
	if a.forward != nil && a.forward.Process != nil {
		_ = a.forward.Process.Kill()
		_ = a.forward.Wait()
	}
}
