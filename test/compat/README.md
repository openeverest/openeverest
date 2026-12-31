# compat e2e suite

The suite installs OpenEverest with Helm on a real cluster, upgrades it and rolls it back, and runs a provider built from this checkout's provider-runtime through it. It checks, end to end, what the [extension compatibility](https://openeverest.io/docs/next/extend/compatibility/) and [upgrade](https://openeverest.io/docs/next/upgrade/upgrade_with_helm/) docs promise users. The logic behind each step has unit tests (`contract`, `api/contract/gate`, `internal/upgrade`, and the helm-unittest suites in `test/chart`); this suite checks that the pieces work together on a cluster: the charts, the CRDs they publish, the upgrade check's hook Job and its RBAC, and the startup gate with its RBAC, Events and readiness.

Once the images are built it takes about a minute: no step waits for anything but the core, the hook Job and the test provider, all from local images.

## What it checks

`TestInstallAndUpgrade` runs these steps on one installation, in order, and stops at the first that fails:

| Step | Promise |
|---|---|
| `FreshInstallPublishesItsWindow` | `helm install` of the core chart labels every core CRD with the release and annotates it with the window. |
| `ProviderBuiltForNewerCoreWaits` | A provider build the core doesn't serve keeps running but never becomes ready, records a `CoreTooOld` Warning Event on its `Provider`, and records no running build. The same build with `openeverest.io/compatibility-acknowledged` set to the installed release starts. |
| `UnsupportedUpgradeIsRefusedBeforeAnythingIsApplied` | The `openeverest-crds` chart refuses an in-place upgrade the target release doesn't list in `openeverest.io/upgradable-from`, with the documented message, and leaves no release behind. |
| `CoreRefusesToUpgradeBeforeItsCRDs` | `helm upgrade openeverest` to a new release refuses while the CRDs still carry the installed one. |
| `CoreRefusesToStartOnOlderCRDs` | `helm upgrade openeverest … --no-hooks --set upgrade.crdChecks=false`, which gets past every chart check as `helm template \| kubectl apply` would, leaves the new controller and server refusing to start on the older CRDs with "Upgrade the CRDs first" in their termination message, while the core that runs stays available. A `helm rollback` then returns to it. |
| `CRDsUpgradeAsDocumented` | `helm upgrade --install openeverest-crds … --take-ownership` adopts the CRDs that the core chart installed, then upgrades them to a release that lists the installed one. The hook Job runs the controller's `upgrade-check` both times. |
| `CoreUpgradesOnceItsCRDsDo` | `helm upgrade openeverest … --reuse-values` passes the core chart's CRD check once the CRDs carry its release. |
| `WaitingProviderStartsByItself` | The waiting provider starts without being touched once the core serves it, records the contract version it runs on its `Provider`, and records a `Supported` Event. |
| `RollbackToOlderCoreIsRefused` | `helm rollback openeverest-crds` to the older release fails in its pre-rollback hook, whose Job refuses the downgrade with the documented message. The CRDs keep the newer release. The revision the refused rollback leaves `pending-rollback` is cleared by rolling back to the revision still deployed, the recovery [the chart's upgrade check docs](../../charts/openeverest/docs/upgrade-check.md) describe. |
| `RunningProviderSurvivesCoreRollbackAndRestart` | `upgrade.acknowledgeUnsupportedFrom` lets the CRDs move back to the older release. Providers that already run then start again after their pods are deleted, although that release doesn't serve them. |
| `NoHooksUpgradeOutsideUpgradableFromIsRefusedAtStartup` | With the release record (`openeverest-release`) naming **this**, `helm upgrade openeverest … --no-hooks` to a controller built as a release that needs a fresh install, which no render check or hook Job stops, leaves the new controller refusing to start with the documented message in its termination message. The controller that runs stays available, and the record keeps **this**. |
| `AcknowledgedUpgradeMovesTheRecord` | The same upgrade with `upgrade.acknowledgeUnsupportedFrom` set to **this** starts the new controller, which moves the record to its release. |

### The releases it installs

Every release is this checkout's chart, `charts/openeverest` (`make dev-chart`), with this checkout's image. The suite stamps its CRDs and its `Chart.yaml` files as a chart release does, so only what the release publishes differs:

- **previous** is `2.0.0-alpha.1`, with the window `[2.0.0-alpha.1, 2.0.0-alpha.1]`, and needs a fresh install. It doesn't serve this checkout's contract version.
- **this** is this checkout as a release: its version and window are `contract.Version` and `[contract.MinVersion, contract.Version]`, what `config/crd` carries. It upgrades **previous** in place.
- **fresh-install-only** is **this**, needing a fresh install.
- Core refuses to start on CRDs older than its own contract version, so **previous** runs this checkout's core built to need only `COMPAT_E2E_PREVIOUS_CONTRACT` (`2.0.0-alpha.1`, `-ldflags -X …/internal/upgrade.contractVersion`), in its own image (`make docker-build-compat-previous`, `previous/`). Every other release runs this checkout's image.
- The **controller release** is this checkout's controller built as `COMPAT_E2E_CONTROLLER_RELEASE` (`99.0.0`), a release that needs a fresh install, in its own image (`make docker-build-compat-controller`, `controller/`), built to need only previous's contract version as well, since it runs on previous's CRDs with the previous core's server. Only a release's build checks the release record at startup; this checkout's image is a development build, which records nothing, so the suite writes the record itself.

The test provider (`provider/`) links this checkout's `contract.Version`, as every provider build links the contract version of the core it is built against. The suite applies its `Provider` and `Deployment` without Helm, as Argo CD does. On that path only the startup gate decides whether the provider starts.

The stamping replaces the stamps that the dev chart's CRDs already carry, and fails if one is missing. A chart that stops shipping them fails the suite instead of being stamped by it.

### What it leaves out

- The render-time check of provider charts (`openeverest-compat-check.yaml`, generated by provider-sdk). It runs Helm `lookup` as the user, which helm-unittest covers in `openeverest/provider-sdk`.
- Installing a Plugin, the Plugin Hub, and the `openeverest.io/incompatible-plugins` policy.
- Upgrades between real releases. 2.0 previews need a fresh install, so there is no supported in-place upgrade to test yet. When the first release that upgrades in place ships, add a lane that installs it from the Helm repository and upgrades it to this checkout.
- Instances and databases: the suite checks the compatibility machinery, not data across an upgrade. The openeverest-v1-to-v2 suite (`test/v1tov2`) does that for the v1 to v2 upgrade.

## Running it

You need Docker, `kind` or `k3d`, and Go. The suite refuses a cluster that already has OpenEverest CRDs, because it replaces them, and it leaves its installation in place for inspection, so start from a fresh cluster:

```sh
make k3d-cluster-reset test-compat-e2e                          # k3d, as for local development
make kind-cluster-up test-compat-e2e CLUSTER_PROVIDER=kind      # kind, as CI runs it
```

Tests never hard-code the core namespace or Service names: the suite installs core into `COMPAT_E2E_NAMESPACE`, which CI sets to a namespace of its own per run.

`make test-compat-e2e` builds the OpenEverest image (`SKIP_IMAGE_BUILD=1` reuses the one you have), builds the test provider, previous core and controller images, builds the dev chart, loads the images into the cluster and runs `go test -tags e2e ./test/compat`. Running the test directly needs these variables, which the make target sets:

| Variable | Meaning |
|---|---|
| `COMPAT_E2E_NAMESPACE` | The namespace to install core into (make variable `OPENEVEREST_NAMESPACE`); the suite never names one itself |
| `COMPAT_E2E_CHART` | The dev chart directory (`make dev-chart`) |
| `COMPAT_E2E_IMAGE` | The OpenEverest image, `repository:tag`, loaded into the cluster |
| `COMPAT_E2E_PROVIDER_IMAGE` | The test provider image, loaded into the cluster |
| `COMPAT_E2E_PREVIOUS_IMAGE` | The previous core image, `repository:tag`, loaded into the cluster |
| `COMPAT_E2E_PREVIOUS_CONTRACT` | The contract version that image needs, which must be previous's |
| `COMPAT_E2E_CONTROLLER_IMAGE` | The controller image built as `COMPAT_E2E_CONTROLLER_RELEASE`, `repository:tag`, loaded into the cluster |
| `COMPAT_E2E_CONTROLLER_RELEASE` | The release that controller is built as |
| `COMPAT_E2E_HELM` | The Helm binary; `helm` if unset. Needs Helm 3.17 or later, for `--take-ownership` |
| `COMPAT_E2E_TIMEOUT` | `go test -timeout` (make variable, default `15m`) |

When a step fails, the suite logs the Helm releases, the CRDs, the `Provider` objects, the pods, the upgrade check's Job logs, the provider logs and the Events.
