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

package kubernetes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"
)

// writeKubeconfig writes a kubeconfig for server to dir/name and returns
// its path.
func writeKubeconfig(t *testing.T, dir, name, server string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	data := `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: ` + server + `
users:
- name: u
  user:
    token: t
contexts:
- name: ctx
  context:
    cluster: c
    user: u
current-context: ctx
`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	return path
}

func TestKubeconfigLoadingRules(t *testing.T) {
	home := homedir.HomeDir()
	list := strings.Join([]string{"a", "b"}, string(filepath.ListSeparator))

	tests := []struct {
		name           string
		path           string
		kubeconfigEnv  string
		wantExplicit   string
		wantPrecedence []string
	}{
		{name: "an explicit path", path: "/some/config", wantExplicit: "/some/config", wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "a leading ~", path: "~/my/config", wantExplicit: filepath.Join(home, "my", "config"), wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "~ alone", path: "~", wantExplicit: home, wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "a ~ inside the path", path: "/a~b/config", wantExplicit: "/a~b/config", wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "a user's home is not expanded", path: "~other/config", wantExplicit: "~other/config", wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "no path: the home directory's .kube/config", wantPrecedence: []string{clientcmd.RecommendedHomeFile}},
		{name: "no path: the files KUBECONFIG lists", kubeconfigEnv: list, wantPrecedence: []string{"a", "b"}},
		{name: "a path and KUBECONFIG: the path wins", path: "/some/config", kubeconfigEnv: list, wantExplicit: "/some/config", wantPrecedence: []string{"a", "b"}},
		{
			name:           "a leading ~ in the files KUBECONFIG lists",
			kubeconfigEnv:  strings.Join([]string{"~/a", "b~", "~"}, string(filepath.ListSeparator)),
			wantPrecedence: []string{filepath.Join(home, "a"), "b~", home},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(clientcmd.RecommendedConfigPathEnvVar, tt.kubeconfigEnv)
			rules := KubeconfigLoadingRules(tt.path)
			assert.Equal(t, tt.wantExplicit, rules.ExplicitPath)
			assert.Equal(t, tt.wantPrecedence, rules.Precedence)
		})
	}
}

// setHome makes dir the home directory homedir.HomeDir finds, on Windows
// too, where it is %USERPROFILE% unless %HOME% or %HOMEDRIVE%%HOMEPATH% is
// set, and makes dir/.kube/config the default kubeconfig, which client-go
// computes once, when it starts. It returns that file's path.
func setHome(t *testing.T, dir string) string {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOMEDRIVE", "")
	t.Setenv("HOMEPATH", "")
	require.Equal(t, dir, homedir.HomeDir())
	orig := clientcmd.RecommendedHomeFile
	clientcmd.RecommendedHomeFile = filepath.Join(dir, clientcmd.RecommendedHomeDir, clientcmd.RecommendedFileName)
	t.Cleanup(func() { clientcmd.RecommendedHomeFile = orig })
	return clientcmd.RecommendedHomeFile
}

func TestNewFindsNoCluster(t *testing.T) {
	dir := t.TempDir()
	typo := filepath.Join(dir, "confg")
	noCurrent := filepath.Join(dir, "no-current-context")
	require.NoError(t, os.WriteFile(noCurrent, []byte(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://first.example:6443
users:
- name: u
  user:
    token: t
contexts:
- name: ctx
  context:
    cluster: c
    user: u
`), 0o600))
	empty := filepath.Join(dir, "empty")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))

	const noCluster = "found no cluster to connect to in the kubeconfig. Pass --kubeconfig, or set KUBECONFIG to the kubeconfig files to use. Looked in: "
	tests := []struct {
		name          string
		kubeconfigEnv string
		// wantErr is the error, with HOMEFILE for the home directory's
		// .kube/config.
		wantErr string
	}{
		{name: "KUBECONFIG names a file that isn't there", kubeconfigEnv: typo, wantErr: noCluster + typo + " (not found)"},
		{
			name:          "KUBECONFIG names files that aren't there",
			kubeconfigEnv: strings.Join([]string{typo, empty}, string(filepath.ListSeparator)),
			wantErr:       noCluster + typo + " (not found), " + empty,
		},
		{name: "no kubeconfig at all", wantErr: noCluster + "HOMEFILE (not found)"},
		{
			name:          "the kubeconfig sets no current-context",
			kubeconfigEnv: noCurrent,
			wantErr: "the kubeconfig sets no current-context, so there is no cluster to connect to. " +
				"Choose one with 'kubectl config use-context <name>'. Looked in: " + noCurrent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			homeFile := setHome(t, t.TempDir())
			t.Setenv(clientcmd.RecommendedConfigPathEnvVar, tt.kubeconfigEnv)
			_, err := New("", zap.NewNop().Sugar(), "openeverest-system")
			require.EqualError(t, err, strings.ReplaceAll(tt.wantErr, "HOMEFILE", homeFile))
		})
	}
}

// TestNewExpandsTildeInKUBECONFIG checks that a KUBECONFIG no shell
// expanded, such as one from an env file, still names the home directory's
// kubeconfig, on Windows %USERPROFILE%\.kube\config.
func TestNewExpandsTildeInKUBECONFIG(t *testing.T) {
	home := t.TempDir()
	homeFile := setHome(t, home)
	require.NoError(t, os.MkdirAll(filepath.Dir(homeFile), 0o700))
	writeKubeconfig(t, filepath.Dir(homeFile), clientcmd.RecommendedFileName, "https://home.example:6443")

	entries := []string{"~/.kube/config"}
	if filepath.Separator != '/' {
		entries = append(entries, `~\.kube\config`)
	}
	for _, entry := range entries {
		t.Run(entry, func(t *testing.T) {
			t.Setenv(clientcmd.RecommendedConfigPathEnvVar, entry)
			k, err := New("", zap.NewNop().Sugar(), "openeverest-system")
			require.NoError(t, err)
			assert.Equal(t, "https://home.example:6443", k.Config().Host)
			assert.Equal(t, homeFile, k.Kubeconfig())
		})
	}
}

func TestNewFindsTheKubeconfig(t *testing.T) {
	dir := t.TempDir()
	first := writeKubeconfig(t, dir, "first", "https://first.example:6443")
	second := writeKubeconfig(t, dir, "second", "https://second.example:6443")
	missing := filepath.Join(dir, "missing")
	list := func(paths ...string) string { return strings.Join(paths, string(filepath.ListSeparator)) }

	tests := []struct {
		name          string
		path          string
		kubeconfigEnv string
		wantHost      string
		wantFile      string
		wantErr       string
	}{
		{name: "the path given", path: second, kubeconfigEnv: first, wantHost: "https://second.example:6443", wantFile: second},
		{name: "the only file KUBECONFIG lists", kubeconfigEnv: first, wantHost: "https://first.example:6443", wantFile: first},
		{name: "KUBECONFIG lists files: the first one wins", kubeconfigEnv: list(second, first), wantHost: "https://second.example:6443", wantFile: second},
		{name: "KUBECONFIG lists a missing file: it is skipped", kubeconfigEnv: list(missing, first), wantHost: "https://first.example:6443", wantFile: first},
		{name: "the path given is missing", path: missing, kubeconfigEnv: first, wantErr: missing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(clientcmd.RecommendedConfigPathEnvVar, tt.kubeconfigEnv)
			k, err := New(tt.path, zap.NewNop().Sugar(), "openeverest-system")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantHost, k.Config().Host)
			assert.Equal(t, tt.wantFile, k.Kubeconfig())
			assert.Equal(t, "openeverest-system", k.Namespace())
		})
	}
}
