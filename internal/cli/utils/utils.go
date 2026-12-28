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

// Package utils provides utility functions for the Everest CLI.
package utils

import (
	"context"
	"errors"
	"net/url"

	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// NewKubeConnector creates a new Kubernetes client for the namespace
// OpenEverest runs in, which its controller stamps on its CRDs.
func NewKubeConnector(l *zap.SugaredLogger, kubeconfigPath string) (kubernetes.KubernetesConnector, error) {
	k, err := kubernetes.NewForCore(context.Background(), kubeconfigPath, l)
	if err != nil {
		if _, ok := errors.AsType[*url.Error](err); ok {
			l.Error("Could not connect to Kubernetes. " +
				"Make sure Kubernetes is running and is accessible from this computer/server.")
		}
		return nil, err
	}
	return k, nil
}
