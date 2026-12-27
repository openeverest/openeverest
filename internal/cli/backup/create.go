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

// Package backup provides CLI business logic for backup management.
package backup

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/clienterr"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/wait"
)

// CreateOptions holds the inputs for the create command.
type CreateOptions struct {
	Instance       string
	Namespace      string
	Class          string
	Storage        string
	VolumeSnapshot bool
	Name           string
	DeletionPolicy string
	Cluster        string
	Context        string
	Wait           bool
	Timeout        time.Duration
}

// CreateRunner creates an on-demand Backup via the Everest API.
type CreateRunner struct {
	config Config
	l      *zap.SugaredLogger
}

// NewCreateRunner creates a new CreateRunner.
func NewCreateRunner(cfg Config, l *zap.SugaredLogger) *CreateRunner {
	cr := &CreateRunner{config: cfg, l: l.With("component", "backup-create")}
	if cfg.Pretty {
		cr.l = zap.NewNop().Sugar()
	}
	return cr
}

// Run creates a Backup and, with opts.Wait, blocks until it reaches a
// terminal state, opts.Timeout elapses (wait.ErrTimeout), or ctx is
// cancelled (context.Canceled).
func (cr *CreateRunner) Run(ctx context.Context, opts CreateOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(authcli.Config{Pretty: cr.config.Pretty}, cr.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	md := metav1.ObjectMeta{Namespace: opts.Namespace}
	if opts.Name != "" {
		md.Name = opts.Name
	} else {
		md.GenerateName = opts.Instance + "-"
	}
	backup := client.Backup{ObjectMeta: md}
	backup.Spec.Origin.Type = backupv1alpha1.BackupOriginTypeInstance
	backup.Spec.Origin.InstanceRef = &commonv1alpha1.ObjectRef{Name: opts.Instance}
	backup.Spec.ClassRef.Name = opts.Class
	if opts.Storage != "" {
		backup.Spec.StorageRef = commonv1alpha1.ObjectRef{Name: opts.Storage}
	}
	if opts.VolumeSnapshot {
		backup.Spec.VolumeSnapshot = &backupv1alpha1.BackupVolumeSnapshot{}
	}
	if opts.DeletionPolicy != "" {
		backup.Spec.DeletionPolicy = backupv1alpha1.BackupDeletionPolicy(opts.DeletionPolicy)
	}

	resp, err := c.CreateBackupWithResponse(ctx, opts.Cluster, opts.Namespace, nil, backup)
	if err != nil {
		return fmt.Errorf("create backup request failed: %w", err)
	}

	if resp.StatusCode() != http.StatusCreated || resp.JSON201 == nil {
		if resp.StatusCode() == http.StatusConflict {
			return fmt.Errorf("backup %q already exists in namespace %q", opts.Name, opts.Namespace)
		}
		if msg, ok := clienterr.Message(clienterr.FromAPIError(resp.JSON422), resp.JSONDefault); ok {
			return fmt.Errorf("server error: %s", msg)
		}
		return fmt.Errorf("unexpected response creating backup: %s", resp.Status())
	}

	name := backupName(resp.JSON201)
	cr.l.Infof("created backup %q for instance %q in namespace %q", name, opts.Instance, opts.Namespace)

	if !opts.Wait {
		return cr.emitCreated(resp.JSON201, name)
	}
	return cr.waitForBackup(ctx, c, resp.JSON201, opts, name)
}

// emitCreated reports a non-waiting create: a success line in pretty mode, or
// the created backup in JSON mode (so `create -o json` is parseable either way).
func (cr *CreateRunner) emitCreated(created *client.Backup, name string) error {
	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("Backup %q created", name))
		return nil
	}
	return writeBackup(created, cr.config.YAML)
}

// waitForBackup blocks until the backup reaches a terminal state, streaming
// progress in pretty mode. JSON mode emits one final object on success.
func (cr *CreateRunner) waitForBackup(
	ctx context.Context,
	c *client.ClientWithResponses,
	created *client.Backup,
	opts CreateOptions,
	name string,
) error {
	var latest *client.Backup
	basePoll := newBackupPoll(c, opts.Cluster, opts.Namespace, name)
	poll := func(ctx context.Context) (*client.Backup, error) {
		b, err := basePoll(ctx)
		if err == nil {
			latest = b
		}
		return b, err
	}

	var onUpdate func(string)
	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Info("Backup %q created; waiting for it to complete...", name))
		onUpdate = func(msg string) {
			_, _ = fmt.Fprintf(os.Stdout, "  %s\n", msg)
		}
	}

	if err := wait.Until(ctx, poll, backupCondition, wait.Options{
		Timeout:  opts.Timeout,
		OnUpdate: onUpdate,
		OnRetry:  func(err error) { cr.l.Warnf("%v — retrying", err) },
	}); err != nil {
		return err
	}

	final := latest
	if final == nil {
		final = created
	}

	if cr.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("Backup %q completed", name))
		return nil
	}
	return writeBackup(final, cr.config.YAML)
}

func writeBackup(b *client.Backup, asYAML bool) error {
	if err := cli.Encode(os.Stdout, b, asYAML); err != nil {
		return fmt.Errorf("failed to encode backup: %w", err)
	}
	return nil
}
