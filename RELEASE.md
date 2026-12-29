# Release Process

This document describes how OpenEverest is versioned and released.

## Versioning

OpenEverest follows [Semantic Versioning](https://semver.org/): `MAJOR.MINOR.PATCH`.

| Kind | Example | Contents |
| ---- | ------- | -------- |
| Major | `2.0.0` | Breaking changes to APIs, CRDs or upgrade paths. |
| Minor | `1.17.0` | New features, backwards compatible. |
| Patch | `1.17.1` | Bug and security fixes only. |
| Dev build | `2.0.0-dev.4` | Snapshot of ongoing development. Not supported for production. |
| Alpha | `2.0.0-alpha1` | Early preview of a major release. Features and APIs may still change. Not supported for production. |
| Beta | `2.0.0-beta1` | Feature-complete preview of a major release, for wider testing. Not supported for production. |
| Release candidate | `1.17.0-rc1` | Candidate build for testing before a release. |

A major release usually goes through dev builds, then alphas, betas and release candidates before GA. Pre-release versions are published as GitHub pre-releases.

## Release Lines

| Line | Branch | Status |
| ---- | ------ | ------ |
| v2 | `main` | Active development. Dev, alpha and beta builds, then release candidates, until v2.0 GA. |
| v1 | `v1.x` | Receives features until v2.0 GA. After v2.0 GA: bug and security fixes only, for **6 months**, then end of life. |

Each minor release gets a `release-X.Y` branch, which receives patch releases. Security fixes are provided for the versions listed in [SECURITY.md](SECURITY.md#supported-versions).

## Cadence

There is no fixed schedule. Minor releases ship when their features are ready, roughly monthly in practice. Patch releases ship as needed. Security fixes follow the timelines in [SECURITY.md](SECURITY.md#response-process).

## Planning and Tracking

- Long-term direction is on the [public roadmap](https://github.com/orgs/openeverest/projects/1).
- Day-to-day development is tracked on the [OpenEverest Development](https://github.com/orgs/openeverest/projects/3) project board.
- Every release, including pre-releases, has a [milestone](https://github.com/openeverest/openeverest/milestones) named after its version, for example `v2.0.0-alpha1`. Issues and pull requests planned for a release are assigned to its milestone, so anyone can see what lands in it. Work that misses a release moves to the next milestone, and the milestone is closed when the release is published.

## Roles

- **Any maintainer** can propose a release, in a GitHub issue, Slack or a community meeting.
- **Release manager:** a member of the `admins` team (see [GOVERNANCE.md](https://github.com/openeverest/governance/blob/main/GOVERNANCE.md#github-permissions-and-administration)) runs the release workflows and publishes the release.

## Core Release Steps

1. **Prepare.** Make sure CI on the source branch is green, including the nightly [release e2e](.github/workflows/release-e2e.yml) run. Patches are merged to `main` or `v1.x` first and cherry-picked to the `release-X.Y` branch. For v2, once `release-X.Y` has a final release, a pull request into it must not change the contract between core and its extensions, so that patch releases never do: CI runs `make check-contract-release` on it, which shows the diff when it fails (see [api/contract/MAINTAINING.md](api/contract/MAINTAINING.md#at-a-release)).
   Check that all issues and pull requests in the release [milestone](https://github.com/openeverest/openeverest/milestones) are done or moved to a later milestone.

   Before a pre-release of a new major line, merge `main` into its release branch, for example `main` into `release-2.0` before `2.0.0-alpha.2`, in a pull request into the release branch. In the merge, take `main`'s side of the files `make generate-contract` writes and run it again. Every v2 release is recorded in `api/contract/releases`, so the release workflow refuses a branch without the contract, and the nightly contract-verify fails on `release-2.0`, which was cut before the contract, until that merge (see [api/contract/MAINTAINING.md](api/contract/MAINTAINING.md#branches-without-the-contract)).
2. **Pre-release.** Run the release workflow with the pre-release version, such as `X.Y.Z-rcN` or, for a major release, `X.0.0-alphaN` / `X.0.0-betaN`:
   - v2: [Release](.github/workflows/release.yml) from `main`;
   - v1: **Release v1** from the `v1.x` branch.

   The workflow creates or updates the `release-X.Y` branch and the tag, builds multi-arch images, and pushes them to GHCR with provenance and SBOM attestations. For v1, it also builds signed `everestctl` binaries and creates a draft GitHub release. For v2, it also builds `everest-v1-to-v2`, the tool that upgrades a v1 installation to the release it is built from, for linux and darwin on amd64 and arm64, and attaches the binaries to the GitHub release of the tag, creating a draft release if there is none yet. With them come their SHA-256 checksums, `everest-v1-to-v2-checksums.txt`, and their build provenance attestation, `everest-v1-to-v2-provenance.sigstore.json`, which `gh attestation verify <binary> --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release.yml` checks. It never replaces the assets of a published release.

   For v2, the workflow also releases `openeverest`, the CLI, through [Release CLI](.github/workflows/release-cli.yml), which builds it from the tag for every platform in `CLI_PLATFORMS` and attaches `openeverest-<os>-<arch>` (`openeverest-windows-amd64.exe` on Windows), their checksums, `openeverest-checksums.txt`, and their provenance, `openeverest-provenance.sigstore.json`, to the same release, in the same way. The CLI is released with core under core's version; that workflow needs nothing else from core, so that the CLI can move to its own repository by copying it. Check a binary with `gh attestation verify <binary> --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release-cli.yml`. To rehearse the CLI release on its own, run Release CLI against an existing pre-release tag.

   For v2, also say how users get to the release: `release_type` `upgradable` (the default) with `min_contract_version`, the oldest contract version it serves, and `upgradable_from`, the releases it can be upgraded from in place, which the workflow refuses to run without; or `fresh-install` when users must install it fresh. The releases in `upgradable_from` must be tagged: their records are read from their tags. Before tagging, the workflow checks that a patch release keeps the contract of its line, records the release in [api/contract/releases](api/contract/releases), which publishes its window on the CRDs the tag ships, and pushes the branch and the tag together. It then opens a pull request against `main` with the record, with auto-merge on: approve it, since `main` works out its contract version from the latest release it has a record of; if another record pull request merged first, re-run the workflow's "Record the release on main" job. Records are frozen once released, and a re-run of the workflow keeps the record and, if the tag is missing, tags the commit that recorded it. A dev build gets no record. How the contract version moves and how releases are recorded: [api/contract/MAINTAINING.md](api/contract/MAINTAINING.md#at-a-release).
   For v2, the workflow also tags the Go modules of this repository, as [versions.yaml](versions.yaml) lists them, each with the prefix of its directory: the core set (the root module, `api/v2` and `client/v2`) at every release, as `vX.Y.Z`, `api/vX.Y.Z` and `client/vX.Y.Z`, and a companion set (`provider-runtime/v2` with `provider-sdk/v2`, and `backupstorageclasses/v2`) at the same version when one of its modules changed since the set's latest tag. The release commit requires each module of the repository at the version it is tagged with, by `go run ./hack/release-modules apply`, and all the tags are pushed with the branch in one atomic push; the workflow then waits until proxy.golang.org serves every tag. Only `vX.Y.Z` gets a GitHub release. Run the workflow with `dry_run` to see every tag and go.mod change a release would make, with nothing pushed; `go run ./hack/release-modules plan -version X.Y.Z` shows the tags locally.
3. **Test.** Validate the pre-release (e2e and upgrade from the previous release). Fix issues and cut a new pre-release if needed.
4. **Release.** Run the same workflow with version `X.Y.Z`.
5. **Helm chart.**
   - v2: the release workflow publishes the chart at every release and pre-release, so there is nothing to run. It packages [charts/openeverest](charts/openeverest) and its CRD chart once, from the tag, with the release version as `version` and `appVersion`, the compatibility annotations and the upgrade check. Once the images exist, it pushes both to `oci://ghcr.io/openeverest/charts`, signs each digest with keyless cosign and attests its provenance there, then attaches the `.tgz` files to the GitHub release of the tag with the same rules as `everest-v1-to-v2`. A re-run never moves a tag in the registry: it attaches the charts the registry already holds. When the release is published, [Pages](.github/workflows/pages.yml) adds them to the Helm repository at `https://openeverest.io/openeverest`. Check a chart with `cosign verify ghcr.io/openeverest/charts/openeverest:X.Y.Z --certificate-identity-regexp '^https://github.com/openeverest/openeverest/.github/workflows/release.yml@' --certificate-oidc-issuer https://token.actions.githubusercontent.com`, and a `.tgz` from the release with `gh attestation verify openeverest-X.Y.Z.tgz --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release.yml`.
   - v1: run [Everest Chart Release](https://github.com/openeverest/helm-charts/actions/workflows/release.yaml) in `openeverest/helm-charts` from its `v1.x` branch with the same version. That repository releases v1 only.
6. **Publish.** Write release notes using the [release notes format](https://github.com/openeverest/specs/blob/main/specs/004-release-notes-format.md). For v2, give the CLI its own section, with its changes and its assets (the `openeverest-*` binaries, checksums and provenance), so that it can become the CLI's own release once the CLI has its own repository. Publish the GitHub release (for v2, edit and publish the draft the workflow created; `gh release create` would fail because it already exists; publishing it adds its chart to the Helm repository), and close the milestone. Publish the [documentation](https://github.com/openeverest/docs) by tagging the docs repository with the same version (see its [README](https://github.com/openeverest/docs#releasing-docs)). Publishing a final release (not a pre-release) triggers the [Homebrew tap](https://github.com/openeverest/homebrew-tap) update of its own line's formula: a v2 release updates the `openeverest` formula from the release's `openeverest-*` binaries, and a v1 release updates `everestctl`. The dispatch is `.github/workflows/homebrew-tap-dispatch.yml` at the tagged commit, so a v2 release branch needs `main`'s copy, which sends `formula: openeverest`, before its first final release.

   For a v1 release published after 2.0.0, untick "Set as the latest release", so the newest v2 release stays the repository's latest and everything that follows `releases/latest` keeps getting v2. If the v1 release becomes latest anyway, the [Release v1 - keep v2 as latest](https://github.com/openeverest/openeverest/blob/v1.x/.github/workflows/release-v1-latest-check.yml) workflow, which runs from the tag, sets the newest v2 release back as latest and fails to tell you. For a v1 patch, bump `everestctlVersion` in [docs/install/_everestctl.js](https://github.com/openeverest/docs/blob/release-1.x/docs/install/_everestctl.js) on the docs repository's `release-1.x` before tagging the docs, so the v1 download commands fetch the new release.
7. **Announce** in [#openeverest-users](https://cloud-native.slack.com/archives/C09RRGZL2UX) on CNCF Slack.

## Providers, Plugins and Other Components

Providers (`provider-*`), plugins (`plugin-*`), monitoring integrations (`monitoring-*`), `provider-sdk` and the Helm charts are versioned and released **independently** of core, each with its own SemVer version.

- Each repository has a manual release workflow that only repository admins can run. It takes `X.Y.Z` or `X.Y.Z-<suffix>`, tags the release, and publishes images or charts to GHCR.
- Dev images are published on every push to `main`.
- Each component should document the core and upstream versions it supports in its README.
- Breaking changes require a major version bump (or a minor bump while the component is `0.x`) and an entry in the release notes.
- A provider's `main` stays releasable against the latest released OpenEverest v2: it requires that release's core tag and a `provider-sdk` release that targets it. A change that needs an unreleased core waits in a draft pull request held until that core release. Requiring core `main` on a provider's `main` is acceptable only in the days just before a core release that the provider's own release follows, never while that release is weeks away (see [Keep `main` releasable](provider-sdk/PROVIDER_DEVELOPMENT.md#keep-main-releasable)).
- After a core release, each provider merges the drafts held for it, re-pinned to the new core and `provider-sdk` tags, before its own release.
- When every extension must release against a core release at once, as on the day of 2.0.0, which accepts only extensions built against it, run [Re-release extensions](.github/workflows/extensions-rerelease.yml) with the core tag, first with `dry_run`. For each repository of [hack/extensions-rerelease/repos.yaml](hack/extensions-rerelease/repos.yaml), in dependency order (monitoring-pmm, whose `api` module the Percona providers require, first), it re-pins the core modules to the tag with `provider-sdk migrate`, runs `make generate`, builds and tests, commits, tags the next minor (the four Percona providers `1.0.0` at a final release), which starts the repository's own release workflows, and waits for the release. It then opens one draft pull request in [openeverest/hub](https://github.com/openeverest/hub) that moves the formulas to the releases: merge it once every release is out. Its summary lists per repository what was released and what failed, with the log; fix a failure by hand and run it again for that repository, which skips what is released already. The workflow's header lists the token it needs. Rehearse it on the last release candidate, for real, before the final release depends on it.
- A provider's shape defaults and documented constants are frozen from its first release built for OpenEverest v2.0.0 until its first release built for v2.1 (see the [Instance defaulting spec](https://github.com/openeverest/specs/blob/main/specs/015-instance-defaulting.md)). They are what an Instance gets for a field it leaves unset, other than capacity: replicas, topology, shard count, proxy type, which components exist, sidecar resources and internal volume sizes. That covers the provider's Go code and, for a field the provider leaves to the operator, the default of the bundled operator version, so an operator or `crVersion` bump must not change it either. Running databases are synced with these values, so changing one silently reshapes or restarts them. If a value proves harmful, for example because it can't be scheduled, loses data or weakens security, the maintainers may change it: the release notes list the change as breaking and tell users to set the value explicitly before upgrading to keep the old one, and the spec is amended. Capacity is not frozen because it is never defaulted: the engine's `storage.size` is required, and unset `resources` mean no requests or limits. Capacity suggestions live in the provider's default presets, the `ClusterInstancePreset` that each topology names in the Provider's `spec.topologies.<name>.defaultPreset`. Presets, schema `default`s and uiSchema may change between releases, since clients write their values into the Instance at create and a change affects only new Instances; keep uiSchema pre-fills equal to the default preset.
