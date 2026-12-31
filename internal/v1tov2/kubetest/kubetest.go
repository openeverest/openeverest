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

// Package kubetest runs the tests of openeverest-v1-to-v2 that need a real API
// server, an envtest one, and the tests that must crash a process: fault
// injection exits, so those tests run it in a subprocess.
//
// The tests that need an API server are skipped unless KUBEBUILDER_ASSETS
// is set, as make test does.
package kubetest

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// Environment variables of a subprocess.
const (
	// SubprocessEnv names the test a subprocess runs as the child.
	SubprocessEnv = "V1TOV2_TEST_SUBPROCESS"
	// KubeconfigEnv is the kubeconfig of the parent's API server.
	KubeconfigEnv = "V1TOV2_TEST_KUBECONFIG"
)

type apiServer struct {
	once sync.Once
	env  *envtest.Environment
	cfg  *rest.Config
	err  error
}

var shared apiServer //nolint:gochecknoglobals // one API server per test binary

// Main runs the tests of a package, then stops its API server, if any.
// Call it from TestMain.
func Main(m *testing.M) {
	code := m.Run()
	if shared.env != nil {
		_ = shared.env.Stop()
	}
	os.Exit(code)
}

// Config returns the configuration of the test binary's API server, which
// it starts on first use. It skips the test unless KUBEBUILDER_ASSETS is
// set. In a subprocess, it returns the configuration of the parent's.
func Config(t *testing.T) *rest.Config {
	t.Helper()
	if path := os.Getenv(KubeconfigEnv); path != "" {
		cfg, err := clientcmd.BuildConfigFromFlags("", path)
		require.NoError(t, err)
		return cfg
	}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: run make test")
	}
	s := &shared
	s.once.Do(func() {
		s.env = &envtest.Environment{}
		s.cfg, s.err = s.env.Start()
	})
	require.NoError(t, s.err)
	return rest.CopyConfig(s.cfg)
}

// Client returns a client of cfg's cluster with the tool's scheme.
func Client(t *testing.T, cfg *rest.Config) client.Client { //nolint:ireturn // the client interface is what tests use
	t.Helper()
	s, err := kube.NewScheme()
	require.NoError(t, err)
	c, err := client.New(cfg, client.Options{Scheme: s})
	require.NoError(t, err)
	return c
}

// Namespace creates a namespace of its own for the test, and returns its
// name.
func Namespace(t *testing.T, c client.Client) string {
	t.Helper()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "t-" + hex.EncodeToString(b)}}
	require.NoError(t, c.Create(t.Context(), ns))
	return ns.Name
}

// Kubeconfig writes a kubeconfig of cfg and returns its path.
func Kubeconfig(t *testing.T, cfg *rest.Config) string {
	t.Helper()
	const name = "envtest"
	kc := clientcmdapi.NewConfig()
	kc.Clusters[name] = &clientcmdapi.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData}
	kc.AuthInfos[name] = &clientcmdapi.AuthInfo{ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData, Token: cfg.BearerToken}
	kc.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	kc.CurrentContext = name
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*kc, path))
	return path
}

// IsSubprocess reports whether the test runs as the child of Subprocess.
func IsSubprocess(t *testing.T) bool {
	t.Helper()
	return os.Getenv(SubprocessEnv) == t.Name()
}

// Subprocess runs the test t again in a child process, against cfg's API
// server, with the environment variables env added, and returns its exit
// code and output. The child knows it is one by IsSubprocess.
func Subprocess(t *testing.T, cfg *rest.Config, env ...string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1") //nolint:gosec // the test binary itself.
	cmd.Env = append(os.Environ(), SubprocessEnv+"="+t.Name(), KubeconfigEnv+"="+Kubeconfig(t, cfg))
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), out.String()
	}
	require.NoError(t, err, out.String())
	return 0, out.String()
}
