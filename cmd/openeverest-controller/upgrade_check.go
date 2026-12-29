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

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

// upgradeCheckCommand is the subcommand that refuses replacing the
// OpenEverest release a cluster runs with one that can't upgrade it in
// place, and installing next to OpenEverest v1. The openeverest-crds chart's pre-install, pre-upgrade and pre-rollback
// hook runs it.
const upgradeCheckCommand = "upgrade-check"

// Exit codes of upgradeCheckCommand, besides exitError.
const (
	exitUpgradeSupported = 0
	exitUpgradeRefused   = 1
)

// upgradeCheckConfig is the parsed command line of upgradeCheckCommand.
type upgradeCheckConfig struct {
	target  upgrade.Target
	timeout time.Duration
	zap     zap.Options
}

func parseUpgradeCheckFlags(args []string, output io.Writer) (upgradeCheckConfig, error) {
	cfg := upgradeCheckConfig{zap: zap.Options{Development: true}}
	var upgradableFrom string
	fs := flag.NewFlagSet(upgradeCheckCommand, flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&cfg.target.Release, "release", "",
		"The OpenEverest release being installed, upgraded or rolled back to. Required.",
	)
	fs.StringVar(&upgradableFrom, "upgradable-from", "",
		"The releases --release upgrades in place from, comma-separated. Empty, it needs a fresh install.",
	)
	fs.StringVar(&cfg.target.AcknowledgedFrom, "acknowledge-unsupported-from", "",
		"An installed release to replace anyway.",
	)
	fs.StringVar(&cfg.target.AcknowledgeValue, "acknowledge-value", upgrade.DefaultAcknowledgeValue,
		"The Helm value that sets --acknowledge-unsupported-from, which a refusal names.",
	)
	fs.DurationVar(&cfg.timeout, "timeout", time.Minute, "How long the check may take.")
	cfg.zap.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if !contract.Valid(cfg.target.Release) {
		return cfg, fmt.Errorf("--release must be a SemVer version, got %q", cfg.target.Release)
	}
	for release := range strings.SplitSeq(upgradableFrom, ",") {
		if release = strings.TrimSpace(release); release != "" {
			cfg.target.UpgradableFrom = append(cfg.target.UpgradableFrom, release)
		}
	}
	return cfg, nil
}

// runUpgradeCheck runs upgradeCheckCommand with args and returns the
// process's exit code: exitUpgradeSupported, exitUpgradeRefused with the
// reason on stderr, or exitError.
func runUpgradeCheck(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseUpgradeCheckFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitUpgradeSupported
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", upgradeCheckCommand, err)
		return exitError
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&cfg.zap), zap.WriteTo(stderr)))

	restConfig, err := ctrl.GetConfig()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: load the Kubernetes client configuration: %v\n", upgradeCheckCommand, err)
		return exitError
	}
	// The CRDs are listed as metadata only, so the scheme needs no
	// apiextensions types.
	c, err := client.New(restConfig, client.Options{Scheme: scheme})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: create the Kubernetes client: %v\n", upgradeCheckCommand, err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(ctrl.SetupSignalHandler(), cfg.timeout)
	defer cancel()
	return upgradeCheck(ctx, c, cfg.target, stdout, stderr)
}

// upgradeCheck runs upgrade.CheckV1, then upgrade.Check, and reports the
// outcome.
func upgradeCheck(ctx context.Context, r client.Reader, target upgrade.Target, stdout, stderr io.Writer) int {
	err := upgrade.CheckV1(ctx, r)
	if err == nil {
		err = upgrade.Check(ctx, r, target)
	}
	if err == nil {
		_, _ = fmt.Fprintf(stdout, "OpenEverest %s can replace the release this cluster runs, if any, in place.\n", target.Release)
		return exitUpgradeSupported
	}
	_, _ = fmt.Fprintln(stderr, err)
	_, refused := errors.AsType[*upgrade.RefusedError](err)
	_, stale := errors.AsType[*upgrade.StaleError](err)
	_, v1 := errors.AsType[*upgrade.V1Error](err)
	if refused || stale || v1 {
		return exitUpgradeRefused
	}
	return exitError
}
