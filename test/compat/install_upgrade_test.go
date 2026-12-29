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

//go:build e2e

package compat_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
)

const (
	// coreNamespace and coreReleaseName are those of the install docs.
	coreNamespace   = "openeverest-system"
	coreReleaseName = "openeverest"
	// crdsRelease is the release the upgrade docs install the openeverest-crds
	// chart as, to upgrade the CRDs before the core.
	crdsRelease = "openeverest-crds"
	// crdsRevisionPrevious and crdsRevisionThis are the revisions of
	// crdsRelease that install previous and this.
	crdsRevisionPrevious = "1"
	crdsRevisionThis     = "2"
)

// TestInstallAndUpgrade walks one installation through the life the
// compatibility and upgrade docs describe, each step relying on the one
// before it, so the first failing step stops the test:
//
//   - a fresh install publishes its window, and a provider built for a newer
//     core waits for it, alive and unready, unless acknowledged;
//   - the openeverest-crds chart refuses an upgrade the release doesn't support,
//     leaving nothing behind, and performs one it does; the core chart
//     upgrades only after it, and core past the chart's checks refuses to
//     start on the older CRDs while the core that runs keeps running;
//   - the waiting provider starts by itself once the core accepts it;
//   - the upgrade check's hook Job refuses a helm rollback to an older core,
//     and the documented recovery clears the release it leaves pending;
//   - a provider that runs keeps running, across a restart, on a core
//     rolled back underneath it;
//   - a controller of a release that can't upgrade the recorded one, which
//     helm upgrade --no-hooks installs, refuses to start and leaves the
//     record alone, unless acknowledged.
func TestInstallAndUpgrade(t *testing.T) { //nolint:paralleltest // steps of one installation, in turn.
	// The core releases the suite installs, all built from the dev chart
	// with this checkout's image. Only what they publish differs.
	//
	// previous is a core release before this one that does not serve
	// providers built against this checkout, as a provider release built
	// for the next core does not run on the current one. It needs a fresh
	// install, like every 2.0 preview so far.
	previous := coreRelease{Version: "2.0.0-alpha.1", Min: "2.0.0-alpha.1", Current: "2.0.0-alpha.1"}
	// this is this checkout as a release that upgrades previous in place:
	// it publishes the window this checkout's CRDs carry.
	this := coreRelease{
		Version: contract.Version, Min: contract.MinVersion, Current: contract.Version,
		UpgradableFrom: []string{previous.Version},
	}
	// freshInstallOnly is this checkout as a release that needs a fresh
	// install.
	freshInstallOnly := coreRelease{Version: contract.Version, Min: contract.MinVersion, Current: contract.Version}

	// The test providers, which both link this checkout's contract version:
	// waiting is a provider release built for a newer core than previous,
	// and acknowledged the same build installed with
	// compatibility.acknowledge.coreVersion set to previous.
	waiting := testProvider{name: "compat-e2e-waiting"}
	acknowledged := testProvider{name: "compat-e2e-acknowledged", acknowledged: previous.Version}

	if cfg.previousContract != previous.Current {
		t.Fatalf("COMPAT_E2E_PREVIOUS_CONTRACT is %s, but previous's contract version is %s: make them equal",
			cfg.previousContract, previous.Current)
	}
	if contract.Compare(previous.Current, contract.Version) >= 0 {
		t.Fatalf("previous (%s) must not serve this checkout's contract version %s: pick an older previous", previous, contract.Version)
	}

	dir := t.TempDir()
	chart := func(name string, r coreRelease) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := buildChart(cfg.chart, path, r); err != nil {
			t.Fatalf("build the chart of %s (%s): %v", name, r, err)
		}
		return path
	}
	previousChart := chart("previous", previous)
	thisChart := chart("this", this)
	freshInstallOnlyChart := chart("fresh-install-only", freshInstallOnly)

	t.Cleanup(func() {
		if t.Failed() {
			dumpDiagnostics(t)
		}
	})

	//nolint:thelper // steps, which t.Run runs below.
	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"FreshInstallPublishesItsWindow", func(t *testing.T) {
			mustHelm(t, append([]string{
				"install", coreReleaseName, previousChart, "--namespace", coreNamespace, "--create-namespace",
				"--wait", "--timeout", "10m",
			}, coreValues(cfg.previousImage)...)...)
			requirePublishes(t, previous)
		}},
		{"ProviderBuiltForNewerCoreWaits", func(t *testing.T) {
			for _, obj := range providerObjects([]testProvider{waiting, acknowledged}) {
				if err := k8s.Create(t.Context(), obj); err != nil {
					t.Fatalf("create %T %s: %v", obj, obj.GetName(), err)
				}
			}
			eventually(t, "the waiting provider records why it waits", func(ctx context.Context) error {
				return gateEventRecorded(ctx, waiting.name, contract.ReasonCoreTooOld)
			})
			eventually(t, "the acknowledged provider starts", func(ctx context.Context) error {
				return startedWith(ctx, acknowledged.name, contract.ReasonCoreTooOldAcknowledged)
			})
			// The Event says the gate held it: it must stay alive, unready.
			requireWaiting(t, waiting.name)
		}},
		{"UnsupportedUpgradeIsRefusedBeforeAnythingIsApplied", func(t *testing.T) {
			out, err := helm(t, append([]string{
				"upgrade", "--install", crdsRelease, crdsChart(freshInstallOnlyChart), "--namespace", coreNamespace,
				"--take-ownership", "--wait",
			}, crdsValues()...)...)
			want := fmt.Sprintf("OpenEverest %s needs a fresh install: it can't upgrade OpenEverest %s in place",
				freshInstallOnly.Version, previous.Version)
			requireRefused(t, out, err, want)
			if out, err := helm(t, "status", crdsRelease, "--namespace", coreNamespace); err == nil {
				t.Fatalf("the refused install left release %s behind:\n%s", crdsRelease, out)
			}
			requirePublishes(t, previous)
		}},
		{"CoreRefusesToUpgradeBeforeItsCRDs", func(t *testing.T) {
			out, err := helm(t, "upgrade", coreReleaseName, thisChart, "--namespace", coreNamespace, "--reuse-values")
			requireRefused(t, out, err, "Ensure that CRDs are upgraded first")
			requirePublishes(t, previous)
		}},
		{"CoreRefusesToStartOnOlderCRDs", func(t *testing.T) {
			// Past the render check, as helm template | kubectl apply or
			// Flux would be, and past the hooks: only core is left to
			// refuse the CRDs of previous.
			mustHelm(t, append([]string{
				"upgrade", coreReleaseName, thisChart, "--namespace", coreNamespace,
				"--reuse-values", "--no-hooks", "--set", "upgrade.crdChecks=false",
			}, imageValues(cfg.image)...)...)
			want := fmt.Sprintf("OpenEverest needs its CRDs at contract version %s or newer", contract.Version)
			for _, component := range []string{"controller", "server"} {
				eventually(t, "the new "+component+" refuses to start", func(ctx context.Context) error {
					return refusedToStart(ctx, component, cfg.image, want, "Upgrade the CRDs first")
				})
			}
			// The rollout is stuck: the core that runs keeps running.
			requireAvailable(t, "openeverest-controller", "openeverest-server")
			requirePublishes(t, previous)
			// Go back to the release that runs, so the upgrade below starts
			// from it.
			mustHelm(t, "rollback", coreReleaseName, "1", "--namespace", coreNamespace, "--no-hooks", "--wait")
		}},
		{"CRDsUpgradeAsDocumented", func(t *testing.T) {
			// First adopt the CRDs at the installed release, as a GitOps
			// setup that manages openeverest-crds on its own does, so that
			// helm rollback has a revision to go back to. Its pre-install
			// hook runs the upgrade check against the live cluster.
			mustHelm(t, append([]string{
				"upgrade", "--install", crdsRelease, crdsChart(previousChart), "--namespace", coreNamespace,
				"--take-ownership", "--wait",
			}, crdsValues()...)...)
			requirePublishes(t, previous)
			mustHelm(t, append([]string{
				"upgrade", "--install", crdsRelease, crdsChart(thisChart), "--namespace", coreNamespace,
				"--take-ownership", "--wait",
			}, crdsValues()...)...)
			requirePublishes(t, this)
		}},
		{"CoreUpgradesOnceItsCRDsDo", func(t *testing.T) {
			mustHelm(t, append([]string{
				"upgrade", coreReleaseName, thisChart, "--namespace", coreNamespace,
				"--reuse-values", "--wait", "--timeout", "10m",
			}, imageValues(cfg.image)...)...)
		}},
		{"WaitingProviderStartsByItself", func(t *testing.T) {
			eventually(t, "the waiting provider starts", func(ctx context.Context) error {
				return startedWith(ctx, waiting.name, contract.ReasonSupported)
			})
		}},
		{"RollbackToOlderCoreIsRefused", func(t *testing.T) {
			out, err := helm(t, "rollback", crdsRelease, crdsRevisionPrevious, "--namespace", coreNamespace, "--wait")
			if err == nil {
				t.Fatalf("helm rollback to %s succeeded over %s:\n%s", previous, this, out)
			}
			// Helm reports only that the hook failed; the Job says why.
			want := fmt.Sprintf("OpenEverest %s is older than OpenEverest %s, which this cluster runs: "+
				"rolling back or downgrading in place isn't supported", previous.Version, this.Version)
			if logs := upgradeCheckLogs(t); !strings.Contains(logs, want) {
				t.Fatalf("the upgrade check Job did not refuse the rollback as a downgrade; want %q in its logs:\n%s", want, logs)
			}
			requirePublishes(t, this)
			// The refused rollback leaves its revision pending-rollback, so
			// every helm upgrade fails until a rollback to the revision still
			// deployed clears it, as charts/openeverest/docs/upgrade-check.md says.
			mustHelm(t, "rollback", crdsRelease, crdsRevisionThis, "--namespace", coreNamespace, "--wait")
			requirePublishes(t, this)
		}},
		{"RunningProviderSurvivesCoreRollbackAndRestart", func(t *testing.T) {
			// Downgrade the CRDs anyway, acknowledged, which is all the
			// startup gate reads: previous no longer serves the providers.
			mustHelm(t, append([]string{
				"upgrade", crdsRelease, crdsChart(previousChart), "--namespace", coreNamespace, "--wait",
				"--set", "upgrade.acknowledgeUnsupportedFrom=" + this.Version,
			}, crdsValues()...)...)
			requirePublishes(t, previous)
			for _, p := range []testProvider{waiting, acknowledged} {
				restartProvider(t, p.name)
			}
		}},
		{"NoHooksUpgradeOutsideUpgradableFromIsRefusedAtStartup", func(t *testing.T) {
			// The controller of a release records its release at startup;
			// this checkout's, a development build, records none. So record
			// the release that runs as a release's controller would have.
			recordRelease(t, this.Version)
			// helm upgrade --no-hooks runs no upgrade check Job, and the
			// render checks pass: the CRDs carry previous, which the core
			// chart of previous expects. Only the controller is left to
			// refuse a release that needs a fresh install.
			mustHelm(t, append([]string{
				"upgrade", coreReleaseName, previousChart, "--namespace", coreNamespace,
				"--reuse-values", "--no-hooks",
			}, controllerImageValues()...)...)
			want := fmt.Sprintf("OpenEverest %s needs a fresh install: it can't upgrade OpenEverest %s in place",
				cfg.controllerRelease, this.Version)
			eventually(t, "the new controller refuses to start", func(ctx context.Context) error {
				return refusedToStart(ctx, "controller", cfg.controllerImage, want)
			})
			// The rollout is stuck: the controller that runs keeps running,
			// and the record keeps its release.
			requireAvailable(t, "openeverest-controller")
			requireRecorded(t, this.Version)
		}},
		{"AcknowledgedUpgradeMovesTheRecord", func(t *testing.T) {
			mustHelm(t, append([]string{
				"upgrade", coreReleaseName, previousChart, "--namespace", coreNamespace,
				"--reuse-values", "--no-hooks", "--wait", "--timeout", "10m",
				"--set", "upgrade.acknowledgeUnsupportedFrom=" + this.Version,
			}, controllerImageValues()...)...)
			requireRecorded(t, cfg.controllerRelease)
		}},
	}
	for _, s := range steps {
		if !t.Run(s.name, s.run) {
			return
		}
	}
}

// coreValues are the values of every install of the core chart, those of
// make helm-install-dev: the core image, and nothing the suite does not
// need, so that installs stay quick.
func coreValues(image string) []string {
	return append(imageValues(image),
		"--set", "telemetry=false",
		"--set", "upgrade.preflightChecks=false",
		"--set", "dbNamespace.enabled=false",
		"--set", "plugins.hub.enabled=false",
	)
}

// imageValues point the core chart's server and controller at image.
func imageValues(image string) []string {
	return []string{
		"--set", "server.image.repository=" + repository(image),
		"--set", "server.image.tag=" + tag(image),
	}
}

// crdsValues are the values of every install of the openeverest-crds chart:
// its upgrade check's hook Job runs this checkout's controller.
func crdsValues() []string {
	return []string{
		"--set", "upgrade.check.image.repository=" + cfg.imageRepository(),
		"--set", "upgrade.check.image.tag=" + cfg.imageTag(),
	}
}

func requirePublishes(t *testing.T, r coreRelease) {
	t.Helper()
	if err := publishes(t.Context(), r); err != nil {
		t.Fatalf("the core CRDs do not publish %s: %v", r, err)
	}
}

// requireRefused fails unless a Helm command failed with want in its output.
func requireRefused(t *testing.T, out string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("helm succeeded; want it to refuse with %q:\n%s", want, out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("helm failed without %q:\n%s", want, out)
	}
}

// requireWaiting fails unless the provider's pod runs, unready, and its
// Provider records no running build.
func requireWaiting(t *testing.T, name string) {
	t.Helper()
	pod, err := providerPod(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if pod.Status.Phase != corev1.PodRunning {
		t.Fatalf("provider %s's pod is %s, want Running: a waiting build stays alive", name, pod.Status.Phase)
	}
	if ready, why := podReady(pod); ready {
		t.Fatalf("provider %s's pod is ready, want it held: %s", name, why)
	}
	for _, s := range pod.Status.ContainerStatuses {
		if s.RestartCount > 0 {
			t.Fatalf("provider %s restarted %d times, want it to wait without restarting", name, s.RestartCount)
		}
	}
	if v, err := runningContractVersion(t.Context(), name); err != nil || v != "" {
		t.Fatalf("Provider %s records running contract version %q (%v), want none while it waits", name, v, err)
	}
}

// startedWith returns nil once the provider's pod is ready, its Provider
// records this checkout's contract version as running, and the startup
// gate recorded why it started with reason.
func startedWith(ctx context.Context, name, reason string) error {
	pod, err := providerPod(ctx, name)
	if err != nil {
		return err
	}
	if ready, why := podReady(pod); !ready {
		return fmt.Errorf("%w: provider %s's pod is not ready: %s", errNotYet, name, why)
	}
	v, err := runningContractVersion(ctx, name)
	if err != nil {
		return err
	}
	if v != contract.Version {
		return fmt.Errorf("%w: Provider %s records running contract version %q, want %q", errNotYet, name, v, contract.Version)
	}
	return gateEventRecorded(ctx, name, reason)
}

// restartProvider deletes the provider's pod and fails unless its
// replacement becomes ready: a build that already ran starts again without
// a compatibility check.
func restartProvider(t *testing.T, name string) {
	t.Helper()
	pod, err := providerPod(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := k8s.Delete(t.Context(), pod); err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("delete provider %s's pod: %v", name, err)
	}
	eventually(t, "provider "+name+" restarts on the older core", func(ctx context.Context) error {
		next, err := providerPod(ctx, name)
		if err != nil {
			return err
		}
		if next.UID == pod.UID {
			return fmt.Errorf("%w: pod %s is not replaced yet", errNotYet, pod.Name)
		}
		if ready, why := podReady(next); !ready {
			return fmt.Errorf("%w: pod %s is not ready: %s", errNotYet, next.Name, why)
		}
		return nil
	})
}

// upgradeCheckLogs returns the logs of the pods of the upgrade check's
// hook Job, which a failed Job keeps.
func upgradeCheckLogs(t *testing.T) string {
	t.Helper()
	pods := &corev1.PodList{}
	if err := k8s.List(t.Context(), pods, client.InNamespace(coreNamespace),
		client.MatchingLabels{"job-name": crdsRelease + "-upgrade-check"},
	); err != nil {
		t.Fatalf("list the upgrade check's pods: %v", err)
	}
	var logs strings.Builder
	for _, p := range pods.Items {
		b, err := clientset.CoreV1().Pods(coreNamespace).GetLogs(p.Name, &corev1.PodLogOptions{}).DoRaw(t.Context())
		if err != nil {
			t.Fatalf("read the logs of %s: %v", p.Name, err)
		}
		fmt.Fprintf(&logs, "--- %s (%s)\n%s\n", p.Name, p.CreationTimestamp.Format(time.RFC3339), b)
	}
	return logs.String()
}

// refusedToStart returns nil once a pod of the core's component, running
// image, has terminated with every one of want in its termination message,
// which the chart takes from the end of its log.
func refusedToStart(ctx context.Context, component, image string, want ...string) error {
	pods := &corev1.PodList{}
	if err := k8s.List(ctx, pods, client.InNamespace(coreNamespace), client.MatchingLabels{
		"app.kubernetes.io/name": "openeverest", "app.kubernetes.io/component": component,
	}); err != nil {
		return fmt.Errorf("list the %s's pods: %w", component, err)
	}
	var seen []string
	for _, p := range pods.Items {
		for _, c := range p.Status.ContainerStatuses {
			if c.Image != image && !strings.HasSuffix(c.Image, "/"+image) {
				continue
			}
			for _, state := range []corev1.ContainerState{c.State, c.LastTerminationState} {
				if state.Terminated == nil {
					continue
				}
				if containsAll(state.Terminated.Message, want) {
					return nil
				}
				seen = append(seen, state.Terminated.Message)
			}
		}
	}
	return fmt.Errorf("%w: no %s pod of %s terminated with %q; seen %q", errNotYet, component, image, want, seen)
}

func containsAll(s string, subs []string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// requireAvailable fails unless every Deployment named, in the core's
// namespace, still has an available replica.
func requireAvailable(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		d := &appsv1.Deployment{}
		if err := k8s.Get(t.Context(), client.ObjectKey{Namespace: coreNamespace, Name: name}, d); err != nil {
			t.Fatalf("read the Deployment %s: %v", name, err)
		}
		if d.Status.AvailableReplicas < 1 {
			t.Fatalf("the Deployment %s has no available replica: a refused rollout replaced the pods that ran", name)
		}
	}
}

// controllerImageValues point the core chart at the suite's previous core
// image, and its controller at the suite's controller, this checkout's
// built as cfg.controllerRelease: both start on the CRDs of previous.
func controllerImageValues() []string {
	return append(imageValues(cfg.previousImage),
		"--set", "controller.image.repository="+repository(cfg.controllerImage),
		"--set", "controller.image.tag="+tag(cfg.controllerImage),
	)
}

// recordRelease writes release into the controller's release record.
func recordRelease(t *testing.T, release string) {
	t.Helper()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: coreNamespace, Name: contract.ReleaseConfigMap},
		Data:       map[string]string{contract.ReleaseKey: release},
	}
	if err := k8s.Create(t.Context(), cm); err != nil {
		t.Fatalf("record the release %s: %v", release, err)
	}
}

// requireRecorded fails unless the controller's release record holds
// release.
func requireRecorded(t *testing.T, release string) {
	t.Helper()
	cm := &corev1.ConfigMap{}
	if err := k8s.Get(t.Context(), client.ObjectKey{Namespace: coreNamespace, Name: contract.ReleaseConfigMap}, cm); err != nil {
		t.Fatalf("read the release record: %v", err)
	}
	if got := cm.Data[contract.ReleaseKey]; got != release {
		t.Fatalf("the release record holds %q, want %q", got, release)
	}
}
