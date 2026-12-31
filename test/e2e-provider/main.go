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

// This package runs the lightweight provider used by the release backup e2e suite.
package main

import (
	"flag"
	"fmt"
	"os"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	"github.com/openeverest/openeverest/provider-runtime/v2/reconciler"
	"github.com/openeverest/openeverest/provider-runtime/v2/server"
)

type provider struct {
	controller.BaseProvider
}

func newProvider(name string) *provider {
	p := &provider{BaseProvider: controller.BaseProvider{ProviderName: name}}
	p.SetShippedBackupClasses([]backupv1.BackupClass{{
		ObjectMeta: metav1.ObjectMeta{Name: backupClassName},
		Spec:       backupClassSpec(name),
	}})
	return p
}

func main() {
	name := flag.String("name", "", "name of the Provider object this provider runs as")
	flag.Parse()
	if *name == "" {
		fmt.Fprintln(os.Stderr, "--name is required")
		os.Exit(2)
	}

	ctx := ctrl.SetupSignalHandler()
	r, err := reconciler.New(ctx, newProvider(*name),
		reconciler.WithServer(server.ServerConfig{Port: 8082}),
		reconciler.WithMetrics("0"),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create the reconciler: %v\n", err)
		os.Exit(1)
	}
	if err := r.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "run the reconciler: %v\n", err)
		os.Exit(1)
	}
}

const backupClassName = "core-e2e-test"

func backupClassSpec(name string) backupv1.BackupClassSpec {
	return backupv1.BackupClassSpec{
		DisplayName:   "Core e2e test",
		ExecutionMode: backupv1.BackupExecutionModeProviderManaged,
		BackupStorageClasses: []backupv1.BackupStorageClassSupport{{
			Name:      "s3",
			AuthModes: []string{"AccessKey"},
			TLS: &backupv1.BackupStorageTLSSupport{
				CustomCA:           backupv1.TLSOptionSupported,
				InsecureSkipVerify: backupv1.TLSOptionSupported,
			},
		}},
		ProviderManaged: &backupv1.ProviderManagedSpec{
			ProviderRef: common.ObjectRef{Name: name},
		},
	}
}
