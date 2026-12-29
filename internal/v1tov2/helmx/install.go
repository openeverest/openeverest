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

package helmx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/postrender"
	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// DefaultTimeout is the timeout of an install, upgrade or uninstall that
// sets none.
const DefaultTimeout = 10 * time.Minute

// ErrNotOurs is the error of the actions that refuse a release the
// migration didn't record, or a release of v1.
var ErrNotOurs = errors.New("the release isn't one this migration installed")

// ChartSource is a chart to install: a local archive, checked against its
// digest, or a chart already loaded, e.g. from a release record.
type ChartSource struct {
	// Archive is the path of a .tgz, and SHA256 its expected digest,
	// required unless Unverified is set.
	Archive    string
	SHA256     string
	Unverified bool
	// Chart is a loaded chart, used when Archive is "".
	Chart *chart.Chart
}

// Load returns the chart.
func (s ChartSource) Load() (*chart.Chart, error) {
	if s.Archive == "" {
		if s.Chart == nil {
			return nil, errors.New("no chart to install")
		}
		return s.Chart, nil
	}
	if s.SHA256 == "" && !s.Unverified {
		return nil, fmt.Errorf("the chart archive %s has no sha256 to check it against", s.Archive)
	}
	return LoadArchive(s.Archive, s.SHA256)
}

// LoadArchive loads the chart archive at path after checking that its
// sha256 is sha, unless sha is "". It reads the file once, so that what it
// checks is what it loads. The error wraps state.ErrDigest on a mismatch.
func LoadArchive(path, sha string) (*chart.Chart, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the work directory the user chose.
	if err != nil {
		return nil, fmt.Errorf("read chart: %w", err)
	}
	if sha != "" {
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != sha {
			return nil, fmt.Errorf("%w: %s has sha256 %s, want %s", state.ErrDigest, path, got, sha)
		}
	}
	ch, err := loader.LoadArchive(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("load chart %s: %w", path, err)
	}
	return ch, nil
}

// InstallOpts configure Install.
type InstallOpts struct {
	Release   string
	Namespace string
	Values    map[string]any
	// PostRender modifies the rendered manifests, nil for none.
	PostRender postrender.PostRenderer
	// Wait waits for the release's resources to be ready, for at most
	// Timeout (DefaultTimeout when 0).
	Wait    bool
	Timeout time.Duration
	// TakeOwnership adopts objects that exist without Helm's ownership
	// metadata. The migration leaves it off, so that a v1 leftover with a
	// v2 object's name fails the install rather than being adopted, but
	// for rollback's reinstall of v1.
	TakeOwnership bool
	DisableHooks  bool
	// CreateNamespace creates the release namespace. Never for the system
	// namespace, whose UID salts the password hashes of v1.
	CreateNamespace bool
	// Recorded are the UIDs of the record Secrets of the releases this
	// migration installed: Recover leaves those to upgrade.
	Recorded []types.UID
}

// Result is what Install did.
type Result struct {
	Release *release.Release
	// Record is the record Secret of the revision written.
	Record Record
	// Upgraded is set when an existing release was upgraded in place
	// rather than installed.
	Upgraded bool
	// Recovered says what Recover did first, "" for nothing.
	Recovered string
}

// Install installs src as o.Release in o.Namespace, or, when that release
// is deployed at the same chart and version, upgrades it in place, which
// applies the manifests again, as everestctl does. A release an
// interrupted run left pending or failed is recovered first (see
// Recover). Installing over a release of another chart or version fails.
//
// Without o.TakeOwnership, a fresh install fails, wrapping
// ErrObjectsExist, when any object it renders exists already, and marks
// every object it creates with state.InstalledByAnnotation.
func (c *Client) Install(ctx context.Context, src ChartSource, o InstallOpts) (*Result, error) {
	ch, err := src.Load()
	if err != nil {
		return nil, err
	}
	c.invalidate()
	recovered, err := c.recover(ctx, o.Namespace, o.Release, o.Recorded, ch.Metadata)
	if err != nil {
		return nil, err
	}
	last, err := c.last(o.Namespace, o.Release)
	if err != nil {
		return nil, err
	}
	res := &Result{Recovered: recovered}
	if last == nil {
		res.Release, err = c.install(ctx, ch, o)
	} else {
		if last.Chart == nil || last.Chart.Metadata == nil ||
			last.Chart.Metadata.Name != ch.Metadata.Name || last.Chart.Metadata.Version != ch.Metadata.Version {
			return nil, fmt.Errorf("the release %s/%s exists, of another chart than %s %s", o.Namespace, o.Release, ch.Metadata.Name, ch.Metadata.Version)
		}
		res.Upgraded = true
		res.Release, err = c.upgrade(ctx, ch, o)
	}
	if err != nil {
		return nil, err
	}
	res.Record, err = c.record(ctx, o.Namespace, o.Release, res.Release.Version)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Upgrade upgrades the release o.Release to src, whatever its chart and
// version, e.g. to reapply a v1 release from its record.
func (c *Client) Upgrade(ctx context.Context, src ChartSource, o InstallOpts) (*Result, error) {
	ch, err := src.Load()
	if err != nil {
		return nil, err
	}
	c.invalidate()
	rel, err := c.upgrade(ctx, ch, o)
	if err != nil {
		return nil, err
	}
	rec, err := c.record(ctx, o.Namespace, o.Release, rel.Version)
	if err != nil {
		return nil, err
	}
	return &Result{Release: rel, Record: rec, Upgraded: true}, nil
}

func timeout(t time.Duration) time.Duration {
	if t == 0 {
		return DefaultTimeout
	}
	return t
}

func (c *Client) install(ctx context.Context, ch *chart.Chart, o InstallOpts) (*release.Release, error) {
	cfg, err := c.actionConfig(o.Namespace)
	if err != nil {
		return nil, err
	}
	in := action.NewInstall(cfg)
	in.ReleaseName = o.Release
	in.Namespace = o.Namespace
	in.CreateNamespace = o.CreateNamespace
	in.TakeOwnership = o.TakeOwnership
	in.DisableHooks = o.DisableHooks
	in.PostRenderer = o.PostRender
	if !o.TakeOwnership {
		in.PostRenderer = &freshInstall{ctx: ctx, c: c, namespace: o.Namespace, release: o.Release, next: o.PostRender}
	}
	in.Wait = o.Wait
	in.Timeout = timeout(o.Timeout)
	rel, err := in.RunWithContext(ctx, ch, o.Values)
	if err != nil {
		return nil, fmt.Errorf("install %s %s as %s/%s: %w", ch.Metadata.Name, ch.Metadata.Version, o.Namespace, o.Release, err)
	}
	return rel, nil
}

func (c *Client) upgrade(ctx context.Context, ch *chart.Chart, o InstallOpts) (*release.Release, error) {
	cfg, err := c.actionConfig(o.Namespace)
	if err != nil {
		return nil, err
	}
	up := action.NewUpgrade(cfg)
	up.Namespace = o.Namespace
	up.TakeOwnership = o.TakeOwnership
	up.DisableHooks = o.DisableHooks
	up.PostRenderer = o.PostRender
	up.Wait = o.Wait
	up.Timeout = timeout(o.Timeout)
	up.MaxHistory = 10
	rel, err := up.RunWithContext(ctx, o.Release, ch, o.Values)
	if err != nil {
		return nil, fmt.Errorf("upgrade %s/%s to %s %s: %w", o.Namespace, o.Release, ch.Metadata.Name, ch.Metadata.Version, err)
	}
	return rel, nil
}

// last returns the latest revision of the release, nil when there is
// none.
func (c *Client) last(namespace, name string) (*release.Release, error) {
	cfg, err := c.actionConfig(namespace)
	if err != nil {
		return nil, err
	}
	h, err := cfg.Releases.History(name)
	if err != nil || len(h) == 0 {
		return nil, nil //nolint:nilerr,nilnil // no release is no error; Helm returns "not found" errors for no history.
	}
	slices.SortFunc(h, func(a, b *release.Release) int { return a.Version - b.Version })
	return h[len(h)-1], nil
}

// Get returns the latest revision of the release, nil when there is none.
func (c *Client) Get(namespace, name string) (*release.Release, error) {
	return c.last(namespace, name)
}

// RecordsOf returns the revisions of the release name in namespace.
func (c *Client) RecordsOf(ctx context.Context, namespace, name string) ([]Record, error) {
	l, err := c.kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: ownerLabel + "=" + owner + "," + nameLabel + "=" + name,
	})
	if err != nil {
		return nil, fmt.Errorf("list the Helm records of %s/%s: %w", namespace, name, err)
	}
	return recordsOf(l.Items)
}

func (c *Client) record(ctx context.Context, namespace, name string, revision int) (Record, error) {
	records, err := c.RecordsOf(ctx, namespace, name)
	if err != nil {
		return Record{}, err
	}
	for _, r := range records {
		if r.Revision == revision {
			return r, nil
		}
	}
	return Record{}, fmt.Errorf("the release %s/%s has no record of revision %d", namespace, name, revision)
}

// Recover makes the release name in namespace upgradable again after a
// run was interrupted in the middle of a Helm action, and says what it
// did, "" for nothing:
//
//   - A release pending-upgrade or pending-rollback is marked failed, so
//     that the next upgrade proceeds. So is a pending-install of v1,
//     which rollback's reinstall leaves: it is upgraded next, never
//     uninstalled.
//   - A release whose install never completed is uninstalled without
//     hooks only by Install, which knows the chart it installs: see
//     recoverInstall. Recover alone refuses it, wrapping ErrNotOurs.
//
// It never uninstalls a release of v1 (see Record.IsV1), and fails,
// wrapping ErrNotOurs, rather than guess about any other release.
func (c *Client) Recover(ctx context.Context, namespace, name string, recorded []types.UID) (string, error) {
	c.invalidate()
	return c.recover(ctx, namespace, name, recorded, nil)
}

// recover is Recover, before installing want, nil when unknown.
func (c *Client) recover(ctx context.Context, namespace, name string, recorded []types.UID, want *chart.Metadata) (string, error) {
	records, err := c.RecordsOf(ctx, namespace, name)
	if err != nil || len(records) == 0 {
		return "", err
	}
	last := records[len(records)-1]
	switch release.Status(last.Status) {
	case release.StatusPendingUpgrade, release.StatusPendingRollback:
		return c.markFailed(namespace, name, last)
	case release.StatusPendingInstall, release.StatusFailed:
		if last.IsV1() {
			if last.Status == release.StatusFailed.String() {
				return "", nil // the next upgrade proceeds from it
			}
			return c.markFailed(namespace, name, last)
		}
		return c.recoverInstall(ctx, namespace, name, records, recorded, want)
	case release.StatusUnknown, release.StatusDeployed, release.StatusUninstalled, release.StatusSuperseded, release.StatusUninstalling:
		return "", nil
	default:
		return "", nil
	}
}

// recoverInstall uninstalls a release whose install never completed,
// only when it is provably the interrupted install of want: no revision
// completed, the migration recorded none of them, the pending revision is
// of want's chart and version, and every object of it that exists was
// created by it (see checkOurs).
func (c *Client) recoverInstall(ctx context.Context, namespace, name string, records []Record, recorded []types.UID, want *chart.Metadata) (string, error) {
	last := records[len(records)-1]
	completed := slices.ContainsFunc(records, func(r Record) bool {
		s := release.Status(r.Status)
		return s == release.StatusDeployed || s == release.StatusSuperseded
	})
	if completed {
		return "", nil // the next upgrade proceeds from a failed revision.
	}
	if slices.ContainsFunc(records, func(r Record) bool { return slices.Contains(recorded, r.Secret.UID) }) {
		return "", fmt.Errorf("%w: %s/%s is %s, though this migration recorded it installed", ErrNotOurs, namespace, name, last.Status)
	}
	if want == nil || last.Chart != want.Name || last.Version != want.Version {
		return "", fmt.Errorf("%w: %s/%s is %s, of chart %s %s, which isn't the chart being installed",
			ErrNotOurs, namespace, name, last.Status, last.Chart, last.Version,
		)
	}
	cfg, err := c.actionConfig(namespace)
	if err != nil {
		return "", err
	}
	rel, err := cfg.Releases.Get(name, last.Revision)
	if err != nil {
		return "", fmt.Errorf("read the release %s/%s: %w", namespace, name, err)
	}
	if err := c.checkOurs(ctx, namespace, name, rel.Manifest); err != nil {
		return "", err
	}
	un := action.NewUninstall(cfg)
	un.DisableHooks = true
	// Wait until its objects are gone, as the install that follows refuses
	// to write over existing ones.
	un.Wait = true
	un.Timeout = DefaultTimeout
	if _, err := un.Run(name); err != nil {
		return "", fmt.Errorf("uninstall the %s release %s/%s: %w", last.Status, namespace, name, err)
	}
	return fmt.Sprintf("uninstalled the %s release %s/%s, revision %d, left by an interrupted install", last.Status, namespace, name, last.Revision), nil
}

// markFailed marks the pending revision last failed, so that the next
// upgrade proceeds.
func (c *Client) markFailed(namespace, name string, last Record) (string, error) {
	cfg, err := c.actionConfig(namespace)
	if err != nil {
		return "", err
	}
	rel, err := cfg.Releases.Get(name, last.Revision)
	if err != nil {
		return "", fmt.Errorf("read the release %s/%s: %w", namespace, name, err)
	}
	rel.SetStatus(release.StatusFailed, "interrupted; marked failed by openeverest-v1-to-v2")
	if err := cfg.Releases.Update(rel); err != nil {
		return "", fmt.Errorf("mark the release %s/%s failed: %w", namespace, name, err)
	}
	return fmt.Sprintf("marked the %s release %s/%s, revision %d, failed", last.Status, namespace, name, last.Revision), nil
}

// UninstallOpts configure Uninstall.
type UninstallOpts struct {
	// DisableHooks skips the release's hooks.
	DisableHooks bool
	// Wait waits for the resources to be deleted, for at most Timeout
	// (DefaultTimeout when 0).
	Wait    bool
	Timeout time.Duration
	// Recorded are the UIDs of the record Secrets this migration
	// recorded: the release is uninstalled only if one of its revisions
	// is among them.
	Recorded []types.UID
}

// Uninstall uninstalls the release name in namespace, which must be one
// this migration recorded, and never one of v1: uninstalling the v1
// release would run its pre-delete hook, which deletes every
// DatabaseCluster. The error wraps ErrNotOurs otherwise. A release that
// doesn't exist is uninstalled already.
func (c *Client) Uninstall(ctx context.Context, namespace, name string, o UninstallOpts) error {
	c.invalidate()
	records, err := c.RecordsOf(ctx, namespace, name)
	if err != nil || len(records) == 0 {
		return err
	}
	last := records[len(records)-1]
	if i := slices.IndexFunc(records, Record.IsV1); i >= 0 {
		return fmt.Errorf("%w: %s/%s has a record of a v1 release (%s %s, revision %d); v1 releases are never uninstalled",
			ErrNotOurs, namespace, name, records[i].Chart, records[i].Version, records[i].Revision,
		)
	}
	if !slices.ContainsFunc(records, func(r Record) bool { return slices.Contains(o.Recorded, r.Secret.UID) }) {
		return fmt.Errorf("%w: %s/%s (%s %s)", ErrNotOurs, namespace, name, last.Chart, last.Version)
	}
	cfg, err := c.actionConfig(namespace)
	if err != nil {
		return err
	}
	un := action.NewUninstall(cfg)
	un.DisableHooks = o.DisableHooks
	un.Wait = o.Wait
	un.Timeout = timeout(o.Timeout)
	un.DeletionPropagation = string(metav1.DeletePropagationBackground)
	if _, err := un.Run(name); err != nil {
		return fmt.Errorf("uninstall %s/%s: %w", namespace, name, err)
	}
	return nil
}
