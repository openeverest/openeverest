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

// Package cli holds commands for accounts command.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/rodaine/table"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	outputcli "github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	cliutils "github.com/openeverest/openeverest/v2/internal/cli/utils"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

type (
	// Config holds the configuration for the accounts subcommands.
	Config struct {
		// KubeconfigPath is a path to a kubeconfig
		KubeconfigPath string
		// OpenEverestNamespace is the value of --openeverest-namespace.
		OpenEverestNamespace string
		// If set, we will print the pretty output.
		Pretty bool
		YAML   bool
		// Writes is set for a command that writes accounts or keys, which
		// runs only against a server this CLI supports
		// (cliutils.CheckServer).
		Writes bool
	}

	// Accounts provides functionality for managing user accounts via the Accounts.
	Accounts struct {
		accountManager accounts.Interface
		l              *zap.SugaredLogger
		config         Config
		kubeClient     kubernetes.KubernetesConnector
	}
)

// NewAccounts creates a new Accounts for running accounts commands.
func NewAccounts(ctx context.Context, c Config, l *zap.SugaredLogger) (*Accounts, error) {
	cli := &Accounts{
		l:      l.With("component", "accounts"),
		config: c,
	}
	if c.Pretty {
		cli.l = zap.NewNop().Sugar()
	}

	k, err := cliutils.NewKubeConnector(ctx, cli.l, c.KubeconfigPath, c.OpenEverestNamespace)
	if err != nil {
		return nil, err
	}
	access := cliutils.ReadOnly
	if c.Writes {
		access = cliutils.Writes
	}
	if err := cliutils.CheckServer(ctx, cli.l, k, access, os.Stderr); err != nil {
		return nil, err
	}
	cli.kubeClient = k
	cli.accountManager = k.Accounts()

	return cli, nil
}

// WithAccountManager sets the account manager for the Accounts.
func (c *Accounts) WithAccountManager(m accounts.Interface) {
	c.accountManager = m
}

// CreateOptions holds options for creating a new user accounts.
type CreateOptions struct {
	// Username is the username for the account.
	Username string
	// Password is the password for the account.
	Password string
}

// Create a new user account.
func (c *Accounts) Create(ctx context.Context, opts CreateOptions) error {
	if err := ValidateUsername(opts.Username); err != nil {
		return err
	}

	if err := ValidatePassword(opts.Password); err != nil {
		return err
	}

	c.l.Infof("Creating user '%s'", opts.Username)
	if err := c.accountManager.Create(ctx, opts.Username, opts.Password); err != nil {
		return err
	}

	c.l.Infof("User '%s' has been created successfully", opts.Username)
	if c.config.Pretty {
		_, _ = fmt.Fprintln(os.Stdout, output.Success("User '%s' has been created successfully", opts.Username))
	}

	return nil
}

// Delete an existing user account.
func (c *Accounts) Delete(ctx context.Context, username string) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}

	c.l.Infof("Deleting user '%s'", username)
	if err := c.accountManager.Delete(ctx, username); err != nil {
		return err
	}

	c.l.Infof("User '%s' has been deleted successfully", username)
	if c.config.Pretty {
		_, _ = fmt.Fprintln(os.Stdout, output.Success("User '%s' has been deleted successfully", username))
	}

	return nil
}

// SetPasswordOptions holds options for setting a new password for user accounts.
type SetPasswordOptions struct {
	// Username is the username for the account.
	Username string
	// NewPassword is a new password for the account.
	NewPassword string
}

// SetPassword sets the password for an existing account.
func (c *Accounts) SetPassword(ctx context.Context, opts SetPasswordOptions) error {
	if err := ValidateUsername(opts.Username); err != nil {
		return err
	}

	if err := ValidatePassword(opts.NewPassword); err != nil {
		return err
	}

	c.l.Infof("Setting a new password for user '%s'", opts.Username)
	if err := c.accountManager.SetPassword(ctx, opts.Username, opts.NewPassword); err != nil {
		return err
	}

	c.l.Infof("Password for user '%s' has been set successfully", opts.Username)
	if c.config.Pretty {
		_, _ = fmt.Fprintln(os.Stdout, output.Success("Password for user '%s' has been set successfully", opts.Username))
	}

	return nil
}

// ListOptions holds options for listing user accounts.
type ListOptions struct {
	NoHeaders bool
	Columns   []string
}

const (
	// ColumnUser is the column name for the user.
	ColumnUser = "user"
	// ColumnCapabilities is the column name for the capabilities.
	ColumnCapabilities = "capabilities"
	// ColumnEnabled is the column name for the enabled status.
	ColumnEnabled = "enabled"
)

// AccountInfo contains information about a user account.
type AccountInfo struct {
	User         string                       `json:"user"`
	Capabilities []accounts.AccountCapability `json:"capabilities"`
	Enabled      bool                         `json:"enabled"`
}

// List all user accounts in the system.
func (c *Accounts) List(ctx context.Context, opts ListOptions) error {
	return c.list(ctx, opts, os.Stdout)
}

func (c *Accounts) list(ctx context.Context, opts ListOptions, w io.Writer) error {
	accountsList, err := c.accountManager.List(ctx)
	if err != nil {
		return err
	}

	users := make([]string, 0, len(accountsList))
	for user := range accountsList {
		users = append(users, user)
	}
	slices.Sort(users)

	accList := make([]AccountInfo, 0, len(users))
	for _, user := range users {
		a := accountsList[user]
		accList = append(accList, AccountInfo{
			User:         user,
			Capabilities: a.Capabilities,
			Enabled:      a.Enabled,
		})
	}

	if !c.config.Pretty {
		return outputcli.Encode(w, accList, c.config.YAML)
	}
	printAccountsTable(w, accList, opts)
	return nil
}

func printAccountsTable(w io.Writer, accList []AccountInfo, opts ListOptions) {
	// Prepare table headings.
	headings := []any{ColumnUser, ColumnCapabilities, ColumnEnabled}
	if len(opts.Columns) > 0 {
		headings = make([]any, 0, len(opts.Columns))
		for _, col := range opts.Columns {
			headings = append(headings, col)
		}
	}
	// Prepare table header.
	tbl := table.New(headings...).WithWriter(w)
	tbl.WithHeaderFormatter(func(format string, vals ...any) string {
		if opts.NoHeaders { // Skip printing headers.
			return ""
		}
		// Otherwise print in all caps.
		return strings.ToUpper(fmt.Sprintf(format, vals...))
	})

	// Return a table row for the given account.
	row := func(acc AccountInfo) []any {
		var row []any
		for _, heading := range headings {
			switch heading {
			case ColumnUser:
				row = append(row, acc.User)
			case ColumnCapabilities:
				row = append(row, acc.Capabilities)
			case ColumnEnabled:
				row = append(row, acc.Enabled)
			}
		}
		return row
	}
	for _, acc := range accList {
		tbl.AddRow(row(acc)...)
	}
	tbl.Print()
}

// GetInitAdminPassword returns the initial admin password, from the Secret
// openeverest-initial-admin-password, which is gone once the admin
// password was changed.
func (c *Accounts) GetInitAdminPassword(ctx context.Context) (string, error) {
	pw, err := c.accountManager.InitialAdminPassword(ctx)
	if errors.Is(err, accounts.ErrNoInitialAdminPassword) {
		return "", fmt.Errorf("cannot retrieve the initial admin password: the Secret %s is gone, "+
			"so the admin password was changed or the Secret deleted", common.InitialAdminPasswordSecretName)
	}
	return pw, err
}

// CreateRSAKeyPair creates a new RSA key pair for user authentication. New RSA key pair is stored in the Kubernetes secret.
func (c *Accounts) CreateRSAKeyPair(ctx context.Context) {
	c.l.Info("Creating/Updating JWT keys and restarting OpenEverest.")
	if err := c.kubeClient.CreateRSAKeyPair(ctx); err != nil {
		c.l.Error(err)
		os.Exit(1)
	}

	c.l.Info("JWT keys have been created/updated successfully")
	if c.config.Pretty {
		_, _ = fmt.Fprintln(os.Stdout, output.Success("JWT keys have been created/updated successfully"))
	}
}
