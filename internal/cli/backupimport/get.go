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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"go.uber.org/zap"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/clienterr"
)

// errNotFound means the server has no backup import with the requested name.
var errNotFound = errors.New("not found")

// GetOptions holds the inputs for the get command.
type GetOptions struct {
	Name      string
	Namespace string
	Cluster   string
	Context   string
}

// GetRunner fetches and prints one backup import.
type GetRunner struct {
	config Config
	l      *zap.SugaredLogger
}

// NewGetRunner creates a new GetRunner.
func NewGetRunner(cfg Config, l *zap.SugaredLogger) *GetRunner {
	gr := &GetRunner{config: cfg, l: l.With("component", "backup-import-get")}
	if cfg.Pretty {
		gr.l = zap.NewNop().Sugar()
	}
	return gr
}

// Run fetches a backup import and prints it to stdout, as a summary (pretty
// mode) or as the raw API object.
func (gr *GetRunner) Run(ctx context.Context, opts GetOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(ctx, authcli.Config{Pretty: gr.config.Pretty}, gr.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	bi, err := getBackupImport(ctx, c, opts.Cluster, opts.Namespace, opts.Name)
	if errors.Is(err, errNotFound) {
		return fmt.Errorf("backup import %q not found in namespace %q", opts.Name, opts.Namespace)
	}
	if err != nil {
		return err
	}

	var buf bytes.Buffer
	if err := gr.render(&buf, bi); err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, buf.String())
	return nil
}

func (gr *GetRunner) render(w io.Writer, bi *client.BackupImport) error {
	if !gr.config.Pretty {
		return encodeBackupImport(w, bi, gr.config.YAML)
	}
	printBackupImport(w, bi)
	return nil
}

func encodeBackupImport(w io.Writer, bi *client.BackupImport, asYAML bool) error {
	if err := cli.Encode(w, bi, asYAML); err != nil {
		return fmt.Errorf("failed to encode backup import: %w", err)
	}
	return nil
}

func printBackupImport(w io.Writer, bi *client.BackupImport) {
	fmt.Fprintf(w, "Backup import: %s\n", dashIfEmpty(bi.Name))
	fmt.Fprintf(w, "Namespace:     %s\n", dashIfEmpty(bi.Namespace))
	fmt.Fprintf(w, "Class:         %s\n", dashIfEmpty(bi.Spec.ClassRef.Name))
	fmt.Fprintf(w, "Storage:       %s\n", dashIfEmpty(bi.Spec.StorageRef.Name))
	fmt.Fprintf(w, "State:         %s\n", dashIfEmpty(string(bi.Status.State)))
	fmt.Fprintf(w, "Discovered:    %d\n", bi.Status.DiscoveredCount)
	fmt.Fprintf(w, "Created:       %d\n", bi.Status.CreatedCount)
	fmt.Fprintf(w, "Age:           %s\n", backupImportAge(bi))
	fmt.Fprintf(w, "Message:       %s\n", dashIfEmpty(bi.Status.Message))
}

// getBackupImport fetches a backup import. The error is errNotFound when the
// server has none with this name.
func getBackupImport(ctx context.Context, c *client.ClientWithResponses, cluster, namespace, name string) (*client.BackupImport, error) {
	resp, err := c.GetBackupImportWithResponse(ctx, cluster, namespace, name)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch backup import %q: %w", name, err)
	}
	switch {
	case resp.StatusCode() == http.StatusNotFound:
		return nil, errNotFound
	case resp.StatusCode() != http.StatusOK || resp.JSON200 == nil:
		if msg, ok := getErrorMessage(resp); ok {
			return nil, fmt.Errorf("server error: %s", msg)
		}
		return nil, fmt.Errorf("unexpected response fetching backup import %q: %s", name, resp.Status())
	}
	return resp.JSON200, nil
}

func getErrorMessage(resp *client.GetBackupImportResponse) (string, bool) {
	return clienterr.Message(clienterr.FromForbiddenError(resp.JSON403), resp.JSON404, resp.JSONDefault)
}
