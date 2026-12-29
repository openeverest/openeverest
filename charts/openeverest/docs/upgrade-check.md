# Upgrade check

The `everest-crds` chart refuses an in-place upgrade from an OpenEverest release that the new release can't upgrade. `templates/check-upgrade.tpl` calls `everest-crds.upgradeCheck` in `templates/_helpers.tpl`, which reads:

- the releases the new one upgrades in place from the `openeverest.io/upgradable-from` annotation of its own `Chart.yaml`. `annotate-chart` records it only for a release, with `UPGRADE_CHECK=true`: `make release` sets it, and the release workflow passes it to `make release-dev` for a pre-release. An empty list means the release needs a fresh install. A chart without the annotation, such as one built from `main` or a feature build, is not checked.
- the installed release from the `openeverest.io/version` label of the core CRDs in the cluster, those of an `openeverest.io` group with the `openeverest.io/crd` label.

It refuses to install over stale CRDs, whatever is acknowledged, and names them: CRDs of an `openeverest.io` group with the `everest.percona.com/crd` or `everest.percona.com/version` label, which an earlier pre-release of OpenEverest 2 left, from before the rename to `openeverest.io` keys.

It also refuses moving to a release older than the one installed, such as a rollback, and says that rolling back or downgrading in place isn't supported. Releases compare by SemVer precedence, which orders pre-releases by their identifiers: `2.0.0-dev.4` counts as newer than `2.0.0-alpha.2`.

It fails the render before anything is applied, so a refused upgrade leaves no failed release behind. `upgrade.acknowledgeUnsupportedFrom` (`everest-crds.upgrade.acknowledgeUnsupportedFrom` when the `openeverest` chart installs the CRDs) lets an upgrade, or a downgrade, from the release it names through. `helm template` and Argo CD render without a cluster, so the check finds no CRDs and passes there.

## Hook Job

Argo CD renders the chart without a cluster, and `helm rollback` re-applies the manifest of an earlier revision without rendering it, so neither runs the render-time check. `templates/upgrade-check-hook.tpl` runs it again, against the cluster, in a Job named `<release>-upgrade-check`, as a `pre-install`, `pre-upgrade` and `pre-rollback` hook (`everest-crds.upgradeCheckHook` in `templates/_helpers.tpl`):

- Argo CD runs `pre-install` and `pre-upgrade` hooks as PreSync hooks, before it applies anything, also when it syncs to an older revision. It ignores `pre-rollback`.
- `helm rollback` runs the `pre-rollback` hooks of the revision it rolls back to, so a release checks the upgrades into it, and the rollbacks to it, only if its chart has the hook. `helm rollback` takes no values: the Job uses the acknowledgement of that revision. A refused rollback leaves its revision `pending-rollback`, and `helm upgrade` then fails with "another operation (install/upgrade/rollback) is in progress": roll back to the revision that is still deployed, `helm rollback <release> <revision>`, to clear it. To roll back anyway, upgrade to that release's chart with `upgrade.acknowledgeUnsupportedFrom` set, or run `helm rollback --no-hooks`.
- `helm install` and `helm upgrade` run it too, after the render-time check has passed.

The Job runs `/openeverest-controller upgrade-check` from the OpenEverest image, `upgrade.check.image`: `ghcr.io/openeverest/openeverest` at the chart's `appVersion` by default, and `openeverest-dev` for a pre-release, which `prepare-chart` sets. The subcommand lives in `internal/upgrade` of this repository and applies the same rules with the same messages, so change both together. It needs an image whose controller has `upgrade-check`, which release images have from the first release that ships it. Its ServiceAccount may only get and list CRDs, and Helm deletes the Job and its RBAC once it succeeds. When it fails, Helm only says that the Job failed; its log says why:

```sh
kubectl logs -n <namespace> job/<release>-upgrade-check
```

The Job lives in `everest-crds`, not in the `openeverest` chart, because the hooks of `everest-crds` run before its CRDs are replaced, whether it's installed on its own, as the `openeverest` chart's subchart, or as its own Argo CD Application. A Job in the `openeverest` chart would read the CRDs that `everest-crds` has already replaced. Like the render-time check, it's rendered only for a chart with the `openeverest.io/upgradable-from` annotation. `upgrade.check.hook.enabled=false` turns it off, for example where its image can't be pulled.

The templates' file names don't end in `.yaml` because `make generate-chart` and the release scripts treat every `templates/*.yaml` as a CRD.

`make test-unit` runs the check against mocked clusters, and renders the hook, with the suites in `test/chart/upgrade-check` at the repository root, whose chart links to the real `_helpers.tpl`.

