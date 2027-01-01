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
| v2 | `main` | Current stable line, in active development. |
| v1 | `v1.x` | From **31 March 2027** (v2.0 GA + 3 months): maintenance mode, security patches and critical bug fixes only. **31 December 2027** (GA + 12 months): end of life, no more releases. |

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

   The workflow creates or updates the `release-X.Y` branch and the tag, builds multi-arch images, and pushes them to GHCR with provenance and SBOM attestations. For v1, it also builds signed `everestctl` binaries and creates a draft GitHub release. For v2, it also builds `openeverest-v1-to-v2`, the tool that upgrades a v1 installation to the release it is built from, for linux and darwin on amd64 and arm64, and attaches the binaries to the GitHub release of the tag, creating a draft release if there is none yet. With them come their SHA-256 checksums, `openeverest-v1-to-v2-checksums.txt`, and their build provenance attestation, `openeverest-v1-to-v2-provenance.sigstore.json`, which `gh attestation verify <binary> --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release.yml` checks. It never replaces the assets of a published release.

   For v2, the workflow also releases `openeverest`, the CLI, through [Release CLI](.github/workflows/release-cli.yml), which builds it from the tag for every platform in `CLI_PLATFORMS` and attaches `openeverest-<os>-<arch>` (`openeverest-windows-amd64.exe` on Windows), their checksums, `openeverest-checksums.txt`, and their provenance, `openeverest-provenance.sigstore.json`, to the same release, in the same way. The CLI is released with core under core's version; that workflow needs nothing else from core, so that the CLI can move to its own repository by copying it. Check a binary with `gh attestation verify <binary> --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release-cli.yml`. To rehearse the CLI release on its own, run Release CLI against an existing pre-release tag.

   For v2, also say how users get to the release: `release_type` `upgradable` (the default) with `min_contract_version`, the oldest contract version it serves, and `upgradable_from`, the releases it can be upgraded from in place, which the workflow refuses to run without; or `fresh-install` when users must install it fresh. The releases in `upgradable_from` must be tagged: their records are read from their tags. Before tagging, the workflow checks that a patch release keeps the contract of its line, records the release in [api/contract/releases](api/contract/releases), which publishes its window on the CRDs the tag ships, and pushes the branch and the tag together. It then opens a pull request against `main` with the record, with auto-merge on: approve it, since `main` works out its contract version from the latest release it has a record of; if another record pull request merged first, re-run the workflow's "Record the release on main" job. Records are frozen once released, and a re-run of the workflow keeps the record and, if the tag is missing, tags the commit that recorded it. A dev build gets no record. How the contract version moves and how releases are recorded: [api/contract/MAINTAINING.md](api/contract/MAINTAINING.md#at-a-release).
   For v2, the workflow also tags the Go modules of this repository, as [versions.yaml](versions.yaml) lists them, each with the prefix of its directory: the core set (the root module, `api/v2` and `client/v2`) at every release, as `vX.Y.Z`, `api/vX.Y.Z` and `client/vX.Y.Z`, and a companion set (`provider-runtime/v2` with `provider-sdk/v2`, and `backupstorageclasses/v2`) at the same version when one of its modules changed since the set's latest tag. The release commit requires each module of the repository at the version it is tagged with, by `go run ./hack/release-modules apply`, and has none of the `replace` directives that point a module of the repository at its directory, with their checksums in each `go.sum` instead, by `go run ./hack/release-modules unreplace`: `go install` and `go run` refuse a module at a version whose `go.mod` has a replace. The tags name that commit, and the commit after it on the release branch restores the replaces. All the tags are pushed with the branch in one atomic push; the workflow then waits until proxy.golang.org serves every tag, and builds the images, the binaries and the chart from the tag. Only `vX.Y.Z` gets a GitHub release. Run the workflow with `dry_run` to see every tag and go.mod change a release would make, with nothing pushed; `go run ./hack/release-modules plan -version X.Y.Z` shows the tags locally.
3. **Test.** Validate the pre-release (e2e and upgrade from the previous release). Fix issues and cut a new pre-release if needed.
4. **Release.** Run the same workflow with version `X.Y.Z`.
5. **Helm chart.**
   - v2: the release workflow publishes the chart at every release and pre-release, so there is nothing to run. It packages [charts/openeverest](charts/openeverest) and its CRD chart once, from the tag, with the release version as `version` and `appVersion`, the compatibility annotations and the upgrade check. Once the images exist, it pushes both to `oci://ghcr.io/openeverest/charts`, signs each digest with keyless cosign and attests its provenance there, then attaches the `.tgz` files to the GitHub release of the tag with the same rules as `openeverest-v1-to-v2`. A re-run never moves a tag in the registry: it attaches the charts the registry already holds. When the release is published, [Pages](.github/workflows/pages.yml) adds them to the Helm repository at `https://openeverest.io/openeverest`. Check a chart with `cosign verify ghcr.io/openeverest/charts/openeverest:X.Y.Z --certificate-identity-regexp '^https://github.com/openeverest/openeverest/.github/workflows/release.yml@' --certificate-oidc-issuer https://token.actions.githubusercontent.com`, and a `.tgz` from the release with `gh attestation verify openeverest-X.Y.Z.tgz --repo openeverest/openeverest --signer-workflow openeverest/openeverest/.github/workflows/release.yml`.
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
- Consumers build against released tags. To build against an untagged commit of core `main` (a pseudo-version) instead, a consumer of the root module, `client/v2`, `provider-runtime/v2` or `provider-sdk/v2` needs more in its own `go.mod`: on `main` those modules require the repository's other modules at a placeholder that is never tagged, the version in their `go.mod` (`v2.0.0-alpha.2.next` today), and Go picks it over the pseudo-version. For each module they require at the placeholder (`api/v2`; for `provider-sdk/v2` also `provider-runtime/v2` and `backupstorageclasses/v2`), require it at the same pseudo-version and add `exclude <module> <placeholder>`, or replace it with that pseudo-version, and drop these lines when re-pinning to a tag. `api/v2` alone needs nothing: it requires no other module of the repository.
- After a core release, each provider merges the drafts held for it, re-pinned to the new core and `provider-sdk` tags, before its own release.
- A provider's shape defaults and documented constants are frozen from its first release built for OpenEverest v2.0.0 until its first release built for v2.1 (see the [Instance defaulting spec](https://github.com/openeverest/specs/blob/main/specs/015-instance-defaulting.md)). They are what an Instance gets for a field it leaves unset, other than capacity: replicas, topology, shard count, proxy type, which components exist, sidecar resources and internal volume sizes. That covers the provider's Go code and, for a field the provider leaves to the operator, the default of the bundled operator version, so an operator or `crVersion` bump must not change it either. Running databases are synced with these values, so changing one silently reshapes or restarts them. If a value proves harmful, for example because it can't be scheduled, loses data or weakens security, the maintainers may change it: the release notes list the change as breaking and tell users to set the value explicitly before upgrading to keep the old one, and the spec is amended. Capacity is not frozen because it is never defaulted: the engine's `storage.size` is required, and unset `resources` mean no requests or limits. Capacity suggestions live in the provider's default presets, the `ClusterInstancePreset` that each topology names in the Provider's `spec.topologies.<name>.defaultPreset`. Presets, schema `default`s and uiSchema may change between releases, since clients write their values into the Instance at create and a change affects only new Instances; keep uiSchema pre-fills equal to the default preset.

## Publishing the Plugin npm Packages

Plugins build with `@openeverest/plugin-sdk` and `@openeverest/plugin-theme`, the packages under [ui/packages](ui/packages) that aren't private (`node ui/npm-packages.mjs list`). They change rarely, so they are not part of the core release: each keeps its own SemVer version and is published when a maintainer decides to.

1. In a pull request, bump the package's `version` in its `package.json` and turn `## Unreleased` in its `CHANGELOG.md` into that version. CI tests the dist-tag rules, packs the packages, runs the publish as a dry run, and fails if a final version is older than npm's `latest`.
2. Merge it.
3. Run [Publish npm packages](.github/workflows/publish-npm.yml) from `main` (or from a `release-*` branch for a fix to an older version), with `packages` empty for all or a list such as `@openeverest/plugin-theme`, `dist_tag` empty unless you choose the tag (below), and `dry_run` on. Check the versions and dist-tags it prints.
4. Run it again with `dry_run` off. Only a maintainer or an admin of the repository can publish; anyone with write access can run the dry run.
5. Check with `npm view @openeverest/plugin-theme dist-tags` (and the same for `plugin-sdk`), and the provenance on the package's page on npmjs.com.

The workflow publishes the version in each `package.json`, and skips one that npm has already, so a re-run publishes only what is missing. npm never lets a published version be replaced: a broken package needs a new version. A pre-release goes to the dist-tag `next` (a dev build to `dev`), so `latest` stays on the newest final release. No tag moves back to an older line: a final release older than `latest` goes to `release-X.Y`, and a pre-release older than `next` (or a dev build older than `dev`), such as 2.0.1-rc.1 while `next` is 2.1.0-rc.1, goes to `next-X.Y` (`dev-X.Y`).

To choose the dist-tag yourself, set `dist_tag`; the dry run prints the tag it would use. Use it to publish a version without moving the tag it would get. For example, hosts up to v2.0.0-alpha.2 need plugin-theme 0.1.x, so to publish plugin-theme 0.2.0 while alpha.2 is the latest core release, run the workflow with `packages` set to `@openeverest/plugin-theme` and `dist_tag` set to `next`: plugins for newer hosts install `@openeverest/plugin-theme@next` or `0.2.0`, and `latest` stays on 0.1.0 until you move it with `npm dist-tag add @openeverest/plugin-theme@0.2.0 latest`. The workflow refuses a tag npm would refuse: one that doesn't start with a letter, holds characters other than letters, digits, `.`, `_` and `-`, or reads as a SemVer range, such as `v2` or `2.x`. It also refuses `latest` for a version older than the current `latest`.

The pack job builds with a read-only token; the publish job publishes through [npm trusted publishing](https://docs.npmjs.com/trusted-publishers), with a provenance attestation and no npm token.

Each package needs, once, a trusted publisher on npmjs.com: in the package's **Settings**, **Trusted publishing**, add a GitHub Actions publisher with organization `openeverest`, repository `openeverest`, workflow filename `publish-npm.yml` and no environment. npm drops a new trusted publisher that hasn't published within 2 days ([Trusted publisher configuration expiry](https://docs.npmjs.com/trusted-publishers)), so add it shortly before the first publish, or add it again. Once the package has published this way, set its **Publishing access** to "Require two-factor authentication and disallow tokens". A new public package under `ui/packages` needs the same before its first publish.
