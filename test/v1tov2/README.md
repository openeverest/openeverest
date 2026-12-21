# everest-v1-to-v2 e2e suite

The suite installs a real OpenEverest v1 on a local k3d (or kind) cluster, puts databases and data in it, and drives `everest-v1-to-v2` against it. It checks what the tool reports and what it changes, with a writer running against every database. Its design follows the "E2E tiers" and "Fault injection" decisions of [#2467](https://github.com/openeverest/openeverest/issues/2467).

## Running it locally

You need Docker, `k3d` (or `kind`), `kubectl`, `helm` and Go. Then:

```sh
make test-v1-to-v2-e2e                                     # everything, full profile, fresh cluster
E2E_PROFILE=smoke make test-v1-to-v2-e2e                    # PXC, PSMDB and PG in one namespace
E2E_REUSE_CLUSTER=1 E2E_RUN=TestAssess make test-v1-to-v2-e2e  # iterate on a test
```

A fresh run takes about 7 minutes to set up v1, its databases and their first backups. With `E2E_REUSE_CLUSTER=1` the suite keeps the cluster and, on the next run, reuses it: setup is idempotent and takes under a minute. Delete it with `k3d cluster delete v1tov2-e2e`.

Every run writes its artifacts under `E2E_ARTIFACTS` (by default a fresh directory under `$TMPDIR`, printed at the start): the tool's workdir and reports per test, `baseline.json` (the snapshot taken after setup), and on failure `diagnostics-*` dumps of the cluster.

## Environment

| Variable | Default | Meaning |
|---|---|---|
| `E2E_CLUSTER` | `v1tov2-e2e` | Name of the cluster |
| `E2E_CLUSTER_PROVIDER` | `k3d` | `k3d`, or `kind` (what CI uses: the CNCF runners don't run k3d's networking) |
| `E2E_REUSE_CLUSTER` | | `1` reuses the cluster when it exists, and keeps it |
| `E2E_KEEP_CLUSTER` | | `1` keeps the cluster after the run |
| `E2E_K3D_ARGS` | | Extra arguments of `k3d cluster create` / `kind create cluster` |
| `E2E_V1_VERSION` | `1.17.1` | OpenEverest v1 version to install |
| `E2E_SOURCE` | `everestctl` | How v1 is installed: `everestctl` (releases `everest-system` and one `everest-db-namespace` release per namespace, named after it) or `helm` (release `everest`) |
| `E2E_PROFILE` | `full` | `full` or `smoke`, see below |
| `E2E_PMM` | on | `0` leaves out PMM and monitoring |
| `E2E_LANE` | | Lane of scenarios to run (`cfg.Lane`); a scenario of a lane skips unless that lane is selected. Empty runs the default scenarios |
| `E2E_TOOL` | | `everest-v1-to-v2` binary to test; empty builds it from the checkout |
| `E2E_TOOL_ARGS` | | Extra arguments of every tool command, space-separated |
| `E2E_ARTIFACTS` | temp dir | Where the artifacts go |
| `E2E_RUN` | | Tests to run, as `go test -run` (make variable) |

## Profiles

- **full**: namespaces `everest` and `a-team`. PXC with HAProxy and with ProxySQL (custom users Secret), a PSMDB replica set exposed through a LoadBalancer with a load balancer config, a sharded PSMDB, PG with PgBouncer and a pod scheduling policy. All on S3 (SeaweedFS) with schedules and PITR, monitored by PMM 3, each with an on-demand backup; RBAC enabled with an extra account.
- **smoke**: the `everest` namespace alone, without PMM, accounts or RBAC.

## Lanes

| Lane | Where | When |
|---|---|---|
| PR smoke | `v1-to-v2-e2e.yml`, smoke profile, v1 1.17.1 with everestctl | Pull requests that touch `cmd/everest-v1-to-v2`, `internal/v1tov2` or `test/v1tov2`, or that carry `v1-to-v2-e2e` (the labeler applies it to those) |
| Tier 1 | `v1-to-v2-e2e.yml`, full profile, {everestctl, helm} × {1.17.1, 1.18.0} | Pull requests labelled `v1-to-v2-e2e-full`, nightly, and on demand |
| Drift | `v1-to-v2-e2e.yml`, `make test-v1-to-v2-drift` | Daily, and on demand |
| Release gate | `release-e2e.yml` dispatched with `v1_to_v2_release=<tag>` | Before announcing a release: the suite of the ref dispatched (the release tag), against the published binary |

Every lane runs `.github/workflows/v1-to-v2-e2e-run.yml`. It writes a job summary with a row per test and subtest (`cmd/e2e-summary` renders `go test -json`) and uploads the artifacts, which include the cluster diagnostics when a lane fails.

The drift check (`drift/`) needs no cluster: it fails when the newest v1 release on GitHub is missing from the tool's `providers.DefaultV1Releases`, or when the operator an engine's newest provider release bundles is further from the operator the newest v1 line installs than the tool allows (`providers.DefaultOperatorMinorSkew`). It runs the tool's own selection, so the rules live in one place.

## Layout

- `framework/`: what the tests build on, in layers. **Fixture**: `cluster.go` (the cluster), `v1.go` (installing v1 with either source), `deps.go` (S3, PMM), `installation.go` (the profiles, and creating them through the v1 API, `v1api.go`). **Workload**: `workload.go` (reading and writing rows with each engine's client, in the database pods), `writer.go` (a writer per database during an operation). **Checks**: `snapshot.go` (what identifies each database: its custom resource, PVCs, pods, Services, credentials, rows), `checks.go` (diffing two snapshots for what a phase must keep). And `tool.go`, which runs the tool, with `FaultEnv` for `EVEREST_V1TOV2_FAULT`.
- `main_test.go`: `TestMain` sets up the cluster and installation once for all tests, seeds a row in each database and takes the baseline snapshot.
- `assess_test.go`: the assess scenarios.

## Adding a scenario

Each phase gets a test file, `<phase>_test.go`, with the `e2e` build tag. A scenario usually:

1. starts writers on the databases it touches: `framework.StartWriters(ctx, cluster, dbs, 2*time.Second)`;
2. runs the tool: `res, err := newTool(t).Run(ctx, "<phase>", ...)`; for interrupt-resume, run it with `RunEnv(ctx, []string{framework.FaultEnv("crash-mid:<phase>/<step>")}, ...)` then again without;
3. stops the writers and checks every acknowledged write survived: `framework.VerifyWrites`;
4. takes a snapshot and diffs it with the baseline, with what the phase must keep: `framework.Diff(baseline, after, framework.Kept{...})`;
5. saves what it learned under `cfg.Artifacts` (`writeArtifact`).

A scenario that only belongs in a lane of its own (fault injection, phases that change v1 for good) skips unless `cfg.Lane` names its lane; a workflow then runs it by passing `lane:` to `v1-to-v2-e2e-run.yml`, so adding a lane is a new lane name and a job (or matrix entry) that passes it.

Tests share one installation and run in file order. A scenario that changes it (pauses a database, switches a namespace) must either undo the change in `t.Cleanup` and take a new baseline, as `TestAssessBlocksPausedDatabase` does, or run last. Phases after `switch` change v1 for good: put them in their own lane (an `E2E_RUN` pattern) with a fresh cluster, rather than after the read-only scenarios.
