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

// Package backupimport provides CLI business logic for backup import management.
package backupimport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rodaine/table"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/clienterr"
	"github.com/openeverest/openeverest/v2/internal/cli/clientmeta"
)

// maxListMessageLen keeps a row of the list readable: a status message can
// hold a whole storage error. `get` prints it in full.
const maxListMessageLen = 80

// Config holds the shared configuration for backup import CLI runners.
type Config struct {
	Pretty bool
	YAML   bool // -o yaml: machine-readable YAML instead of JSON when Pretty is false
}

// ListOptions holds the inputs for the list command.
type ListOptions struct {
	Namespace string
	Cluster   string
	Context   string
}

// ListRunner lists backup imports via the OpenEverest API.
type ListRunner struct {
	config Config
	l      *zap.SugaredLogger
}

// NewListRunner creates a new ListRunner.
func NewListRunner(cfg Config, l *zap.SugaredLogger) *ListRunner {
	lr := &ListRunner{config: cfg, l: l.With("component", "backup-import-list")}
	if cfg.Pretty {
		lr.l = zap.NewNop().Sugar()
	}
	return lr
}

// Run fetches the backup imports of a namespace and prints them to stdout,
// newest first, as a table (pretty mode) or as the raw API objects.
func (lr *ListRunner) Run(ctx context.Context, opts ListOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(ctx, authcli.Config{Pretty: lr.config.Pretty}, lr.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	imports, err := listBackupImports(ctx, c, opts.Cluster, opts.Namespace)
	if err != nil {
		return err
	}
	clientmeta.SortByRecency(imports, func(bi *client.BackupImport) *metav1.ObjectMeta { return &bi.ObjectMeta })

	var buf bytes.Buffer
	if err := lr.render(&buf, imports); err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, buf.String())
	return nil
}

func listBackupImports(ctx context.Context, c *client.ClientWithResponses, cluster, namespace string) ([]client.BackupImport, error) {
	resp, err := c.ListBackupImportsWithResponse(ctx, cluster, namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to list backup imports in namespace %q: %w", namespace, err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		if msg, ok := clienterr.Message(resp.JSONDefault); ok {
			return nil, fmt.Errorf("server error: %s", msg)
		}
		return nil, fmt.Errorf("unexpected response listing backup imports in namespace %q: %s", namespace, resp.Status())
	}
	return resp.JSON200.Items, nil
}

func (lr *ListRunner) render(w io.Writer, imports []client.BackupImport) error {
	if !lr.config.Pretty {
		if err := cli.Encode(w, imports, lr.config.YAML); err != nil {
			return fmt.Errorf("failed to encode backup imports: %w", err)
		}
		return nil
	}
	printBackupImportTable(w, imports)
	return nil
}

func printBackupImportTable(w io.Writer, imports []client.BackupImport) {
	tbl := table.New("NAME", "NAMESPACE", "CLASS", "STORAGE", "STATE", "DISCOVERED", "CREATED", "AGE", "MESSAGE").WithWriter(w)
	for i := range imports {
		bi := &imports[i]
		tbl.AddRow(
			dashIfEmpty(bi.Name),
			dashIfEmpty(bi.Namespace),
			dashIfEmpty(bi.Spec.ClassRef.Name),
			dashIfEmpty(bi.Spec.StorageRef.Name),
			dashIfEmpty(string(bi.Status.State)),
			bi.Status.DiscoveredCount,
			bi.Status.CreatedCount,
			backupImportAge(bi),
			dashIfEmpty(shortMessage(bi.Status.Message)),
		)
	}
	tbl.Print()
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func backupImportAge(bi *client.BackupImport) string {
	if bi.CreationTimestamp.IsZero() {
		return "-"
	}
	return duration.ShortHumanDuration(time.Since(bi.CreationTimestamp.Time))
}

// shortMessage fits a status message in a table cell: on one line and at most
// maxListMessageLen characters long.
func shortMessage(msg string) string {
	runes := []rune(strings.Join(strings.Fields(msg), " "))
	if len(runes) <= maxListMessageLen {
		return string(runes)
	}
	return string(runes[:maxListMessageLen-3]) + "..."
}
