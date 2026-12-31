// everest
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

package backupimport

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/client/v2"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/clienterr"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/wait"
)

// CreateOptions holds the inputs for the create command.
type CreateOptions struct {
	Namespace     string
	Name          string // empty lets the server generate one from BackupStorage
	BackupClass   string
	BackupStorage string
	Cluster       string
	Context       string
	Wait          bool
	Timeout       time.Duration
}

// CreateRunner creates a BackupImport via the OpenEverest API.
type CreateRunner struct {
	config Config
	l      *zap.SugaredLogger
}

// NewCreateRunner creates a new CreateRunner.
func NewCreateRunner(cfg Config, l *zap.SugaredLogger) *CreateRunner {
	cr := &CreateRunner{config: cfg, l: l.With("component", "backup-import-create")}
	if cfg.Pretty {
		cr.l = zap.NewNop().Sugar()
	}
	return cr
}

// Run creates a BackupImport and, with opts.Wait, blocks until it reaches a
// terminal state, opts.Timeout elapses (wait.ErrTimeout), or ctx is
// cancelled (context.Canceled).
func (cr *CreateRunner) Run(ctx context.Context, opts CreateOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(ctx, authcli.Config{Pretty: cr.config.Pretty}, cr.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	created, err := createBackupImport(ctx, c, opts)
	if err != nil {
		return err
	}
	cr.l.Infof("created backup import %q from backup storage %q in namespace %q", created.Name, opts.BackupStorage, opts.Namespace)

	if !opts.Wait {
		return cr.emitCreated(created)
	}
	return cr.waitForBackupImport(ctx, c, created, opts)
}

func createBackupImport(ctx context.Context, c *client.ClientWithResponses, opts CreateOptions) (*client.BackupImport, error) {
	md := metav1.ObjectMeta{Namespace: opts.Namespace, Name: opts.Name}
	if opts.Name == "" {
		md.GenerateName = opts.BackupStorage + "-"
	}
	body := client.BackupImport{ObjectMeta: md}
	body.Spec.ClassRef.Name = opts.BackupClass
	body.Spec.StorageRef.Name = opts.BackupStorage

	resp, err := c.CreateBackupImportWithResponse(ctx, opts.Cluster, opts.Namespace, nil, body)
	if err != nil {
		return nil, fmt.Errorf("create backup import request failed: %w", err)
	}
	if resp.StatusCode() == http.StatusCreated && resp.JSON201 != nil {
		return resp.JSON201, nil
	}
	if resp.StatusCode() == http.StatusConflict && opts.Name != "" {
		return nil, fmt.Errorf("backup import %q already exists in namespace %q", opts.Name, opts.Namespace)
	}
	if msg, ok := clienterr.Message(
		resp.JSON400,
		clienterr.FromForbiddenError(resp.JSON403),
		resp.JSON404,
		clienterr.FromAPIError(resp.JSON409),
		clienterr.FromAPIError(resp.JSON422),
		resp.JSONDefault,
	); ok {
		return nil, fmt.Errorf("server error: %s", msg)
	}
	return nil, fmt.Errorf("unexpected response creating backup import: %s", resp.Status())
}

// emitCreated reports a create that does not wait: a success line in pretty
// mode, the created backup import otherwise.
func (cr *CreateRunner) emitCreated(created *client.BackupImport) error {
	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("Backup import %q created", created.Name))
		return nil
	}
	return encodeBackupImport(os.Stdout, created, cr.config.YAML)
}

// waitForBackupImport blocks until the import reaches a terminal state.
// Progress goes to stdout in pretty mode and to the log otherwise, where
// stdout only gets the final object, once the import succeeded.
func (cr *CreateRunner) waitForBackupImport(
	ctx context.Context,
	c *client.ClientWithResponses,
	created *client.BackupImport,
	opts CreateOptions,
) error {
	latest := created
	fetch := newBackupImportPoll(c, opts.Cluster, opts.Namespace, created.Name)
	poll := func(ctx context.Context) (*client.BackupImport, error) {
		bi, err := fetch(ctx)
		if err == nil {
			latest = bi
		}
		return bi, err
	}

	onUpdate := func(msg string) { cr.l.Infof("backup import %q: %s", created.Name, msg) }
	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Info("Backup import %q created; waiting for it to complete...", created.Name))
		onUpdate = func(msg string) {
			_, _ = fmt.Fprintf(os.Stdout, "  %s\n", msg)
		}
	}

	if err := wait.Until(ctx, poll, backupImportCondition, wait.Options{
		Timeout:  opts.Timeout,
		OnUpdate: onUpdate,
		OnRetry:  func(err error) { cr.l.Warnf("%v — retrying", err) },
	}); err != nil {
		return err
	}

	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success(
			"Backup import %q completed: %d discovered, %d created",
			latest.Name, latest.Status.DiscoveredCount, latest.Status.CreatedCount,
		))
		return nil
	}
	return encodeBackupImport(os.Stdout, latest, cr.config.YAML)
}
