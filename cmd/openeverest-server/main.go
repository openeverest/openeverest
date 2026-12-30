// everest
// Copyright (C) 2023 Percona LLC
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
// Package main is the entry point of the service.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"
	ctrlruntimelog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/internal/config"
	"github.com/openeverest/openeverest/v2/internal/logger"
	"github.com/openeverest/openeverest/v2/internal/server"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

const (
	contextTimeout = 10 * time.Second
	// startupCheckTimeout bounds the reads of startupCheck.
	startupCheckTimeout = time.Minute
	// serviceAccountNamespaceFile holds the namespace of the pod's
	// ServiceAccount, the server's namespace.
	serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
)

func main() {
	logger := logger.MustInitLogger(true, "openeverest-server")
	defer logger.Sync() //nolint:errcheck
	l := logger.Sugar()

	// This is required because controller-runtime requires a logger
	// to be set within 30 seconds of the program initialization.
	log := zapr.NewLogger(logger)
	ctrlruntimelog.SetLogger(log)

	c, err := config.ParseConfig()
	if err != nil {
		l.Fatalf("Failed parsing config: %+v", err)
	}
	if !c.Verbose {
		logger = logger.WithOptions(zap.IncreaseLevel(zap.InfoLevel))
		l = logger.Sugar()
	}
	l.Debug("Debug logging enabled")

	// Before the server writes anything or serves a request: it must not
	// run next to OpenEverest v1, nor on CRDs older than it needs.
	if err := runStartupCheck(); err != nil {
		l.Fatalf("Refusing to start: %v", err)
	}

	tCtx, tCancel := context.WithCancel(context.Background())

	server, err := server.NewEverestServer(tCtx, c, l)
	if err != nil {
		l.Fatalf("Error creating Everest Server\n: %s", err)
	}

	go func() {
		err := server.Start(tCtx)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			l.Fatal(err)
		}
	}()

	server.StartTelemetry(tCtx)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit

	tCancel()
	ctx, cancel := context.WithTimeout(context.Background(), contextTimeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		l.Error(errors.Join(err, errors.New("could not shut down Everest")))
	} else {
		l.Info("Everest shut down")
	}

	l.Info("Exiting")
}

// runStartupCheck runs startupCheck with a client of its own.
func runStartupCheck() error {
	cfg, err := ctrlconfig.GetConfig()
	if err != nil {
		return fmt.Errorf("load the Kubernetes client configuration: %w", err)
	}
	r, err := ctrlclient.New(cfg, ctrlclient.Options{})
	if err != nil {
		return fmt.Errorf("create the Kubernetes client: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), startupCheckTimeout)
	defer cancel()
	return startupCheck(ctx, r, serverNamespace())
}

// startupCheck refuses starting the server next to OpenEverest v1
// (upgrade.CheckV1) and on core CRDs older than it needs, or without them
// (upgrade.CheckCRDs). A read the server may not make fails it, like a
// refusal: the chart's openeverest-server ClusterRole grants the v1 reads,
// and its openeverest-crd-reader ClusterRole the CRD reads.
func startupCheck(ctx context.Context, r ctrlclient.Reader, namespace string) error {
	if err := upgrade.CheckV1(ctx, r); err != nil {
		return err
	}
	return upgrade.CheckCRDs(ctx, r, namespace)
}

// serverNamespace returns the server's namespace, POD_NAMESPACE or its
// ServiceAccount's, or "" out of a cluster: it only goes into messages.
func serverNamespace() string {
	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		return ns
	}
	data, err := os.ReadFile(serviceAccountNamespaceFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
