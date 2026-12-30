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
	"errors"
	"fmt"

	"go.uber.org/zap"

	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/clienterr"
	"github.com/openeverest/openeverest/v2/internal/cli/confirm"
	"github.com/openeverest/openeverest/v2/internal/cli/deletion"
)

// DeleteOptions configures `backup-import delete`.
type DeleteOptions struct {
	Name            string
	Namespace       string
	Cluster         string
	Context         string // overrides the active context when set
	Yes             bool   // skip the confirmation prompt
	MachineReadable bool   // -o json|yaml was passed; forces non-interactive regardless of --verbose
	IgnoreNotFound  bool   // treat "backup import already gone" as a successful delete

	// IsTerminal overrides the TTY check for the prompt. Set in tests.
	IsTerminal func() bool
}

// Deleter implements `backup-import delete` business logic.
type Deleter struct {
	config Config
	l      *zap.SugaredLogger
}

// NewDeleter returns a new Deleter.
func NewDeleter(cfg Config, l *zap.SugaredLogger) *Deleter {
	d := &Deleter{config: cfg, l: l.With("component", "backup-import-deleter")}
	if cfg.Pretty {
		d.l = zap.NewNop().Sugar()
	}
	return d
}

// Run confirms and deletes the backup import.
func (d *Deleter) Run(ctx context.Context, opts DeleteOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(ctx, authcli.Config{Pretty: d.config.Pretty}, d.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	// The server answers 204 to the delete of an import that does not exist,
	// so only this check can tell. When it fails for another reason, the
	// delete goes on and reports what is wrong.
	_, err = getBackupImport(ctx, c, opts.Cluster, opts.Namespace, opts.Name)
	if errors.Is(err, errNotFound) {
		if !opts.IgnoreNotFound {
			return fmt.Errorf("backup import %q not found in namespace %q", opts.Name, opts.Namespace)
		}
		return d.emitAlreadyGone(opts)
	}
	if err != nil {
		d.l.Warnf("pre-delete check for backup import %q failed, proceeding without it: %v", opts.Name, err)
	}

	confirmOpts := confirm.Options{Yes: opts.Yes, JSON: opts.MachineReadable, IsTerminal: opts.IsTerminal}
	msg := fmt.Sprintf("Delete backup import %q in namespace %q? The backups it created are kept.", opts.Name, opts.Namespace)
	if err := confirm.YesNo(ctx, confirmOpts, msg); err != nil {
		return err
	}

	resp, err := c.DeleteBackupImportWithResponse(ctx, opts.Cluster, opts.Namespace, opts.Name, nil)
	if err != nil {
		return fmt.Errorf("delete backup import request failed: %w", err)
	}
	alreadyGone, err := deletion.CheckDeleteResponse(resp.StatusCode(), resp.Status(), "backup import", opts.Name, opts.Namespace, opts.IgnoreNotFound,
		func() (string, bool) {
			return clienterr.Message(clienterr.FromForbiddenError(resp.JSON403), clienterr.FromAPIError(resp.JSON409), resp.JSONDefault)
		})
	if err != nil {
		return err
	}
	if alreadyGone {
		return d.emitAlreadyGone(opts)
	}

	d.l.Infof("deleted backup import %q in namespace %q", opts.Name, opts.Namespace)
	return deletion.EmitDeleted(d.config.Pretty, d.config.YAML, "backup import", opts.Name, opts.Namespace)
}

func (d *Deleter) emitAlreadyGone(opts DeleteOptions) error {
	return deletion.EmitAlreadyGone(d.config.Pretty, d.config.YAML, "backup import", opts.Name, opts.Namespace)
}
