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

package extension

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validPluginYAML = `
apiVersion: extensions.openeverest.io/v1alpha1
kind: Plugin
metadata:
  name: sample-plugin
spec:
  displayName: Sample Plugin
  backend:
    externalUrl: https://example.com/plugin
  frontend:
    bundlePath: /main.js
  enabled: true
`

func TestReadPluginManifest_HTTPValid(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(validPluginYAML))
	}))
	defer srv.Close()

	plugin, err := readPluginManifest(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plugin.Name != "sample-plugin" {
		t.Fatalf("got name %q, want %q", plugin.Name, "sample-plugin")
	}
	if plugin.Spec.Backend == nil || plugin.Spec.Backend.ExternalURL != "https://example.com/plugin" {
		t.Fatalf("unexpected backend: %+v", plugin.Spec.Backend)
	}
}

func TestReadPluginManifest_HTTPStatusError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := readPluginManifest(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for HTTP 404, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("error %q does not contain HTTP 404", err.Error())
	}
}

func TestReadPluginManifest_HTTPContextCanceled(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-block
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		close(block)
		srv.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := readPluginManifest(ctx, srv.URL)
	if err == nil {
		t.Fatal("expected error on context deadline exceeded, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded error, got: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("request did not respect context timeout: took %v", elapsed)
	}
}

func TestReadPluginManifest_HTTPOversizedBody(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := bytes.Repeat([]byte("a"), 32*1024)
		for r.Context().Err() == nil {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	_, err := readPluginManifest(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for oversized manifest, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected size limit error, got: %v", err)
	}
}

func TestReadPluginManifest_LocalFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	validPath := filepath.Join(dir, "plugin.yaml")
	if err := os.WriteFile(validPath, []byte(validPluginYAML), 0o600); err != nil {
		t.Fatalf("write valid manifest: %v", err)
	}

	plugin, err := readPluginManifest(context.Background(), validPath)
	if err != nil {
		t.Fatalf("unexpected error reading valid local file: %v", err)
	}
	if plugin.Name != "sample-plugin" {
		t.Fatalf("got name %q, want %q", plugin.Name, "sample-plugin")
	}

	invalidPath := filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(invalidPath, []byte("metadata:\n  unknownField: true\n"), 0o600); err != nil {
		t.Fatalf("write invalid manifest: %v", err)
	}
	if _, err := readPluginManifest(context.Background(), invalidPath); err == nil {
		t.Fatal("expected error for invalid YAML manifest, got nil")
	}
}
