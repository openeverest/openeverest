# Upgrade check

The `openeverest-crds` chart refuses an in-place upgrade from an OpenEverest release that the new release can't upgrade. `templates/check-upgrade.tpl` calls `openeverest-crds.upgradeCheck` in `templates/_helpers.tpl`, which reads:

- the releases the new one upgrades in place from the `openeverest.io/upgradable-from` annotation of its own `Chart.yaml`. `annotate-chart` records it only for a release, with `UPGRADE_CHECK=true`: `make release` sets it, and the release workflow passes it to `make release-dev` for a pre-release. An empty list means the release needs a fresh install. A chart without the annotation, such as one built from `main` or a feature build, is not checked.
- the installed release from the `openeverest.io/version` label of the core CRDs in the cluster, those of an `openeverest.io` group with the `openeverest.io/crd` label.

It refuses to install over stale CRDs, whatever is acknowledged, and names them: CRDs of an `openeverest.io` group with the `everest.percona.com/crd` or `everest.percona.com/version` label, which an earlier pre-release of OpenEverest 2 left, from before the rename to `openeverest.io` keys.

It also refuses moving to a release older than the one installed, such as a rollback, and says that rolling back or downgrading in place isn't supported. Releases compare by SemVer precedence, which orders pre-releases by their identifiers: `2.0.0-dev.4` counts as newer than `2.0.0-alpha.2`.

It fails the render before anything is applied, so a refused upgrade leaves no failed release behind. `upgrade.acknowledgeUnsupportedFrom` (`openeverest-crds.upgrade.acknowledgeUnsupportedFrom` when the `openeverest` chart installs the CRDs) lets an upgrade, or a downgrade, from the release it names through. `helm template` and Argo CD render without a cluster, so the check finds no CRDs and passes there.

## Hook Job

Argo CD renders the chart without a cluster, and `helm rollback` re-applies the manifest of an earlier revision without rendering it, so neither runs the render-time check. `templates/upgrade-check-hook.tpl` runs it again, against the cluster, in a Job named `<release>-upgrade-check`, as a `pre-install`, `pre-upgrade` and `pre-rollback` hook (`openeverest-crds.upgradeCheckHook` in `templates/_helpers.tpl`):

- Argo CD runs `pre-install` and `pre-upgrade` hooks as PreSync hooks, before it applies anything, also when it syncs to an older revision. It ignores `pre-rollback`.
- `helm rollback` runs the `pre-rollback` hooks of the revision it rolls back to, so a release checks the upgrades into it, and the rollbacks to it, only if its chart has the hook. `helm rollback` takes no values: the Job uses the acknowledgement of that revision. A refused rollback leaves its revision `pending-rollback`, and `helm upgrade` then fails with "another operation (install/upgrade/rollback) is in progress": roll back to the revision that is still deployed, `helm rollback <release> <revision>`, to clear it. To roll back anyway, upgrade to that release's chart with `upgrade.acknowledgeUnsupportedFrom` set, or run `helm rollback --no-hooks`.
- `helm install` and `helm upgrade` run it too, after the render-time check has passed.

The Job runs `/openeverest-controller upgrade-check` from the OpenEverest image, `upgrade.check.image`: `ghcr.io/openeverest/openeverest` at the chart's `appVersion` by default, and `openeverest-dev` for a pre-release, which `prepare-chart` sets. The subcommand lives in `internal/upgrade` of this repository and applies the same rules with the same messages, so change both together. It needs an image whose controller has `upgrade-check`, which release images have from the first release that ships it. It also refuses running next to OpenEverest v1, like the render guard below. Its ServiceAccount may only get and list CRDs, and get the Deployment `everest-operator` and the Namespace `everest-system`, and Helm deletes the Job and its RBAC once it succeeds. When it fails, Helm only says that the Job failed; its log says why:

```sh
kubectl logs -n <namespace> job/<release>-upgrade-check
```

The Job lives in `openeverest-crds`, not in the `openeverest` chart, because the hooks of `openeverest-crds` run before its CRDs are replaced, whether it's installed on its own, as the `openeverest` chart's subchart, or as its own Argo CD Application. A Job in the `openeverest` chart would read the CRDs that `openeverest-crds` has already replaced. Like the render-time check, it's rendered only for a chart with the `openeverest.io/upgradable-from` annotation. `upgrade.check.hook.enabled=false` turns it off, for example where its image can't be pulled.

The templates' file names don't end in `.yaml` because `make generate-chart` and the release scripts treat every `templates/*.yaml` as a CRD.

`make test-unit` runs the check against mocked clusters, and renders the hook, with the suites in `test/chart/upgrade-check` at the repository root, whose chart links to the real `_helpers.tpl`.

## OpenEverest v1

v1 and v2 share the chart name `openeverest`, so `helm upgrade` of a v1 release to a 2.x chart, or a v2 install into a cluster that runs v1, would otherwise pass every check. The `openeverest` chart's `templates/check-v1.yaml` fails the render, on every install and upgrade, when the cluster runs v1: the Deployment `everest-operator` exists in `everest-system`, where v1's chart always installs it, and that Namespace lacks the `migration.openeverest.io/switched` annotation (`openeverest.v1Check` in `templates/_v1-check.tpl`). Only `openeverest-v1-to-v2` moves v1 to v2: its switch annotates the Namespace before it installs v2 and deletes v1's operator, and its rollback removes the annotation. The message links [Upgrade from OpenEverest v1](https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/).

The same rule, with the same message (`internal/upgrade.CheckV1`), runs in the hook Job above, and in `openeverest-controller` and `openeverest-server` at startup, before either starts anything, for installs that render without the cluster and skip hooks: `helm template | kubectl apply`, Flux, or Argo CD with hooks off. A read they may not make fails the check (fail closed): the chart grants each the reads by name. `make test-unit` runs the render guard with the suite in `test/chart/v1-check`, whose chart links to the real `_v1-check.tpl`.

## Core on older CRDs

`templates/check-crd.yaml` refuses `helm upgrade openeverest` until the CRDs carry the chart's release, but only when Helm renders against the cluster. So `openeverest-controller` and `openeverest-server` also check the CRDs at startup, before anything starts and in the same step as the v1 check: if a CRD they serve is missing, or its `openeverest.io/contract-version` annotation is older than their own contract version, they exit with:

```text
OpenEverest needs its CRDs at contract version <version> or newer (<the CRDs at fault>). Upgrade the CRDs first: helm upgrade --install openeverest-crds oci://ghcr.io/openeverest/charts/openeverest-crds --version <release> --namespace <namespace> --take-ownership. See https://openeverest.io/docs/current/upgrade/upgrade_with_helm/
```

`<release>` is the release the binary was built as. A development build, which has none, leaves `--version` out.

This covers `helm template | kubectl apply`, `helm upgrade --no-hooks`, Flux, Argo CD and `helm rollback` to a release whose CRDs were since rolled back. An equal or newer contract version passes: the CRDs go first in an upgrade, and a patch release keeps its line's contract version, so upgrading core alone within a line passes. A development build compares its tree's development contract version, such as `2.0.0-alpha.2.next`, which the CRDs of the same tree carry, so `make deploy` and Tilt pass. With the RollingUpdate strategy the pods that run keep running while the new ones fail. Every authenticated identity may get the core CRDs by name (the `openeverest-crd-reader` ClusterRole), and a read core may not make fails the check.

## The controller's release record

The checks above read the CRDs before they are replaced, so they don't run when the chart is applied without rendering against the cluster and without hooks: `helm template | kubectl apply`, `helm upgrade --no-hooks`, Flux with `disableHooks`, `upgrade.check.hook.enabled=false`, or CRDs applied on their own. By the time core starts, the CRDs already carry the new release.

So the controller records the release it runs in the ConfigMap `openeverest-release` in its namespace, which only it writes and Helm doesn't render. At startup, before it starts anything and in the same step as the v1 check, the controller of a release compares the recorded release with its own, with the rules and messages of the checks above:

- it starts for its own release, a release it upgrades in place from (its `upgradableFrom`, which `make generate-contract` writes into `internal/upgrade`), and the release `upgrade.acknowledgeUnsupportedFrom` names, which the chart passes as `--acknowledge-unsupported-from` (it defaults to `openeverest-crds.upgrade.acknowledgeUnsupportedFrom`);
- it starts without a record: a fresh install, a migration from v1, or a release older than the record;
- a development build, whose version isn't the release its tree was cut as, neither checks nor moves the record;
- it refuses anything else, a newer release (a rollback) included, and exits.

The record moves to the new release only once the check passes. With the RollingUpdate strategy the controller that runs keeps running while the new one fails, so a refused upgrade is a stuck rollout, and the new pods' logs and termination message say why:

```sh
kubectl logs -n <namespace> deployment/openeverest-controller
```

Set `upgrade.acknowledgeUnsupportedFrom` to the release the message names to start anyway.

The controller's Deployment owns the record: `helm upgrade` keeps both, and `helm uninstall` deletes the Deployment and the garbage collector the record, so a fresh install in the same namespace starts without one. The controller reads and updates the record by name, and creates it with the bootstrap Role's `configmaps` `create` in its namespace.
