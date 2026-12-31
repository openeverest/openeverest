# openeverest-v1-to-v2 e2e suite

The suite installs a real OpenEverest v1 on a kind (CI) or k3d (local) cluster, puts databases and data in it, and drives `openeverest-v1-to-v2` against it. It checks what the tool reports and what it changes, with a writer running against every database. Its design follows the "E2E tiers" and "Fault injection" decisions of [#2467](https://github.com/openeverest/openeverest/issues/2467).

## Running it locally

You need Docker, `k3d` or `kind`, `kubectl`, `helm` and Go. Then:

```sh
make test-v1-to-v2-e2e                                         # the default lane, full profile, fresh k3d cluster
E2E_CLUSTER_PROVIDER=kind E2E_PROFILE=smoke make test-v1-to-v2-e2e  # what the PR smoke lane runs
E2E_REUSE_CLUSTER=1 E2E_RUN=TestAssess make test-v1-to-v2-e2e  # iterate on a test
```

The lanes that plan install v2's core from a chart the tool is given with `--core-chart`: a tool built from the checkout has no published chart of its own. By default the suite downloads the latest v2 release's (`E2E_CORE_CHART_VERSION`), but the tool of a checkout emits the API of that checkout, which a released core may refuse. To migrate into the core of the checkout, as CI does, build it first:

```sh
make v1-to-v2-e2e-core   # bin/v1-to-v2-e2e-core: images.tar and openeverest-<version>.tgz
E2E_CORE_CHART=$(ls bin/v1-to-v2-e2e-core/openeverest-*.tgz) E2E_CORE_IMAGES=bin/v1-to-v2-e2e-core/images.tar \
  E2E_LANE=switch make test-v1-to-v2-e2e
```

`v1-to-v2-e2e-core` builds the server and controller image from the checkout, and packages `charts/openeverest` with the server's image repository set to `openeverest.local/openeverest`, which no registry has: v2 can only run the image the suite loads into its cluster. Lanes that switch check that v2's server and controller run it.

A fresh run takes 7 to 15 minutes to set up v1, its databases and their first backups. With `E2E_REUSE_CLUSTER=1` the suite keeps the cluster and reuses it on the next run: setup is idempotent and takes under a minute. Objects that already exist are kept as they are, so start from a fresh cluster when you change a profile. Delete the cluster with `k3d cluster delete v1tov2-e2e` (or `kind delete cluster --name v1tov2-e2e`).

On kind, the suite makes a 4-node cluster (`kind.yaml`). Each node advertises the host's CPUs, so the full profile's ~7 CPUs of requests schedule on a 4-vCPU host. It also gives LoadBalancer Services an address, as k3d does.

Every run writes its artifacts under `E2E_ARTIFACTS` (by default a fresh directory under `$TMPDIR`, printed at the start):

- the tool's workdir per test, with each run's stderr (`run-NN-<phase>.stderr`) and reports;
- the before and after states each phase was compared on (`<test>/before-*.json`, `after-*.json`);
- `baseline.json`, the snapshot taken after setup;
- on failure, `diagnostics-*` dumps of the cluster.

## Environment

| Variable | Default | Meaning |
|---|---|---|
| `E2E_CLUSTER` | `v1tov2-e2e` | Name of the cluster |
| `E2E_CLUSTER_PROVIDER` | `k3d` | `k3d`, or `kind`, which CI uses |
| `E2E_REUSE_CLUSTER` | | `1` reuses the cluster when it exists, and keeps it |
| `E2E_KEEP_CLUSTER` | | `1` keeps the cluster after the run |
| `E2E_K3D_ARGS` | | Extra arguments of `k3d cluster create` / `kind create cluster` |
| `E2E_V1_VERSION` | `1.17.1` | OpenEverest v1 version to install. everestctl's checksum must be in `framework/tool.go` |
| `E2E_SOURCE` | `everestctl` | How v1 is installed: `everestctl` (releases `everest-system` and one `everest-db-namespace` release per namespace, named after it) or `helm` (release `everest`) |
| `E2E_PROFILE` | `full` | `full` or `smoke`, see below |
| `E2E_PMM` | on | `0` leaves out PMM and monitoring |
| `E2E_LANE` | `default` | Lane of scenarios to run, one of `framework.Lanes`; an unknown lane fails the run |
| `E2E_INDEX` | live | Plugin Hub index of the phases that take `--index` (assess, plan, run), in every lane: a URL or a file |
| `E2E_INDEX_LIVE` | | `1`: `E2E_INDEX` is a copy of the live index, as the nightly downloads it, so tests expect what the live index may change |
| `E2E_CORE_CHART` | | OpenEverest chart that plan installs, an archive or a directory (`make v1-to-v2-e2e-core`); empty downloads the release `E2E_CORE_CHART_VERSION` names |
| `E2E_CORE_CHART_VERSION` | `2.0.0-alpha.2` | Published OpenEverest chart that plan installs without `E2E_CORE_CHART` (`framework.DefaultCoreChartVersion`) |
| `E2E_CORE_IMAGES` | | Image archive, as `docker save` writes it, that the suite loads into the cluster: the images of `E2E_CORE_CHART` |
| `E2E_CHARTS` | registry | Directory of provider charts, `<chart>-<version>.tgz` as `helm pull` saves them, of the phases that take `--charts` (assess, plan, run), in every lane |
| `E2E_TOOL` | | `openeverest-v1-to-v2` binary to test; empty builds it from the checkout |
| `E2E_TOOL_ARGS` | | Extra arguments of every tool command, space-separated. Not `--index` or `--charts`, which other commands refuse: use `E2E_INDEX` and `E2E_CHARTS` |
| `E2E_ARTIFACTS` | temp dir | Where the artifacts go |
| `E2E_RUN` | | Tests to run, as `go test -run` (make variable) |
| `E2E_TIMEOUT` | `110m` | `go test -timeout` (make variable) |
| `E2E_ROLLBACK_FROM` | | Lane `rollback`: the steps of switch to crash after and roll back from, comma-separated, or `all`; by default two in the smoke profile, five in the full one |
| `E2E_ROLLBACK_UPGRADE_TO` | `1.18.0` | Lane `rollback`: the v1 release to upgrade to with everestctl after a rollback; `none` skips it |

## Profiles

- **full**: namespaces `everest` and `a-team`.
  - PXC with HAProxy, and PXC with ProxySQL and a custom users Secret.
  - A PSMDB replica set exposed through a LoadBalancer with a load balancer config.
  - A sharded PSMDB.
  - PG with PgBouncer and a pod scheduling policy.
  - Every database on S3 (SeaweedFS) with schedules and PITR, monitored by PMM 3, and with an on-demand backup.
  - RBAC enabled, with an extra account.
- **smoke**: the `everest` namespace alone, without PMM, accounts or RBAC.

## Lanes

| Lane | Where | When |
|---|---|---|
| PR smoke | `v1-to-v2-e2e.yml`: smoke profile, v1 1.17.1 with everestctl, pinned Hub index, the checkout's core, a job per lane of `framework.Lanes` | Pull requests that touch the tool, the suite, or what they build on (`contract/`, `pkg/`, `dev/`, `go.mod`, `go.sum`, `Makefile`), or the core they migrate into (`charts/openeverest/`, `build/package/server/`), or that carry `v1-to-v2-e2e` |
| Tier 1 | `v1-to-v2-e2e.yml`: full profile over {everestctl, helm} × {1.17.1, 1.18.0} × `framework.Lanes`, the checkout's core; the `full-smoke` lanes then run the API integration suite (`api-tests/`) against the migrated install | Pull requests labelled `v1-to-v2-e2e-full` (pinned index), nightly (live index), on demand (`core=release` migrates into a published chart, `core-version`) |
| Drift | `v1-to-v2-e2e.yml`: `make test-v1-to-v2-drift` | Daily, on demand |
| Release gate | `release-e2e.yml`, dispatched from the release tag with `v1_to_v2_release=<tag>` | Before announcing a release: the suite of the tag, against the published binary |

The labeler would apply `v1-to-v2-e2e` to the pull requests the smoke lane runs on, but it doesn't start (#4003). The lane checks the paths itself.

In `v1-to-v2-e2e.yml`, Prepare downloads the Plugin Hub index once per run, with retries, and Build the core runs `make v1-to-v2-e2e-core` once; every lane reads the index and loads the core from those artifacts. The release gate tests a published tool, which installs its own release's chart.

Every lane runs `.github/workflows/v1-to-v2-e2e-run.yml` on `ubuntu-latest`. The CNCF runners can't run PXC in kind: their host's mysqld AppArmor profile confines mysqld inside the kind nodes, and it must not be unloaded on those shared nodes. The run workflow:

- writes a job summary with a row per test and subtest (`cmd/e2e-summary` renders `go test -json`), and the peak memory and disk use;
- uploads the artifacts, with the cluster diagnostics when the lane fails or is cancelled.

With `api-tests`, the run workflow then runs the API integration suite against the install the lane migrated, as ci.yaml runs it on a fresh install: `make ci-init` and `make test` in `api-tests/`, with `OPENEVEREST_NAMESPACE=everest-system`, through a port-forward to the kept `everest` Service, with the server's rate limit raised to the 500 `make deploy` sets. Only `full-smoke` finalizes, and only into the checkout's core, whose version the suite checks. Its result is a line of the job summary, and its Playwright report is in the lane's artifact, under `api-tests/`.

A failed nightly opens or comments on the issue "openeverest-v1-to-v2 nightly e2e is failing", the API suite's failures included.

The drift check (`drift/`) needs no cluster. It fails in two cases:

- the newest v1 release on GitHub is missing from the tool's `providers.DefaultV1Releases`;
- the operator an engine's newest provider release bundles is further from the operator the newest v1 line installs than the tool allows (`providers.DefaultOperatorMinorSkew`).

Drift already tracked (`knownDrift`) is skipped, so that a red lane means new drift. The check runs the tool's own selection, so the rules live in one place.

## Layout

- `framework/` holds what the tests build on, in layers:
  - **Fixture**:
    - `cluster.go`: the cluster;
    - `v1.go`: installing v1 with either source;
    - `deps.go`: S3 and PMM;
    - `installation.go`: the profiles, and creating them through the v1 API (`v1api.go`).
  - **Workload**:
    - `workload.go`: reading and writing rows with each engine's client, from a client pod per engine and namespace, through the database's Service;
    - `writer.go`: a writer per database during a phase. Each write has a token unique to the run and the scenario, and is retried on transport errors. An outage is `OutageFailures` failed writes in a row. Every acknowledged write is read back in one query per database. `CheckOutages` reports each database's outages with their durations, and fails a database over the phase's `Budget`: the longest outage, the writes the database rejected outside an outage, and the share of failed writes. `NoOutage`, the zero `Budget`, allows no failed write.
  - **Checks**:
    - `snapshot.go`: what identifies each database: its custom resource, PVCs, pods and restarts, Services with their ports, annotations and load balancer address, credentials and rows;
    - `objects.go`: every object of the cluster, hashed by part;
    - `checks.go` and `state.go`: comparing them.
  - **Lanes**: `lanes.go`.
  - **Tool**: `tool.go` runs the tool, with a timeout and `FaultEnv` for `OPENEVEREST_V1TOV2_FAULT`.
- `main_test.go`: `TestMain` checks the lane, sets up the cluster and the installation once for all tests, and takes the baseline snapshot. It fails a run in which no test of the lane ran. Setup writes `installation.Rows` to every database before its on-demand backup (`framework.BackupName`), so a restore of that backup can be checked against them. It waits for a backup that is already running (a v1 schedule's) to finish first, and takes a backup that failed again.
- `assess_test.go`: the assess scenarios.
- `plan_prepare_test.go`: the plan and prepare scenario.
- `switch_test.go`: the switch scenarios.

## Adding a scenario

Each phase gets a test file, `<phase>_test.go`, with the `e2e` build tag. A scenario that changes v1 for good belongs in a lane of its own: add the lane to `framework.Lanes` and to the `lane` lists of the smoke and tier 1 matrices in `v1-to-v2-e2e.yml`.

The lanes:

- `default`: the scenarios that leave v1 as they found it (`assess_test.go`).
- `plan-prepare`: `plan_prepare_test.go`. Plan must block on exactly the engines no provider release takes over yet (`wantChosen`), or stop on an engine whose provider releases install a Provider under a pre-GA name, and the scenario then deletes those engines' databases. It plans and prepares the rest with writers running, interrupts prepare and resumes it, and checks that nothing but the migration's own objects changed.
- `switch`: `switch_test.go`, switch-smoke and op-minor-plus-one/psmdb. It plans and prepares, then switches with writers running, and checks that no write failed or was lost, no database pod was replaced or restarted, nothing changed but what switch is to change (`switchChanges`), v1's platform Secrets and ConfigMaps stayed as they were, byte for byte, v2 and its providers run, each provider's operator runs at the locked version on its own CRDs (PSMDB's a minor ahead of v1's), and v1's accounts log in to v2 with their v1 passwords, after which v2 stores their hashes at 600,000 iterations.
- `switch-interrupted`: `switch_test.go`, interrupt-resume. As `switch`, but switch crashes after each of its steps in turn and is resumed each time.
- `full-smoke`: `migrate_test.go`, `schedules_test.go`, `platform_test.go`. `run --yes`, then `run --finalize` (with `--remove-olm-crds` when v1 installed OLM), with writers running: every database adopted with an outage budget by topology, the pin gone, v1's backups converted and restorable, and nothing but v1 removed at finalize. Then each converted schedule, moved to a few minutes ahead, takes a backup that succeeds and that its provider mirrors into a `Backup`; and each account, admin's included, reaches through v2's API what it did through v1's: the namespaces and databases it lists, and by database whether it may read it, its backups and its credentials.
- `engines`: `migrate_test.go`, `idle_test.go`. Adopts one database at a time, a subtest per database that `E2E_RUN` selects, and checks the others are untouched. Then adopts `pg-idle`, a PostgreSQL database with point-in-time recovery that the lane creates before switch and nothing writes to, with `--backup-timeout 15m`: its adoption must not wait for a transaction to commit (#4049). Adopt waits for its point-in-time recovery window for two minutes at most, then finishes with a note that the window hasn't opened yet and reports no first v2 backup, unless something committed and the window opened. Before switch it also deletes, as v1's UI does when keeping the data, a backup of `psmdb-rs` and a PostgreSQL database `pg-gone` it backed up: adopt converts neither to a v2 `Backup` (#4068). It also takes a backup of `psmdb-rs` that it labels as the operator's schedule does: adopt converts it and removes that label, and once the converted `Backup` is deleted, v2's provider doesn't mirror the operator's backup to a `Backup` again. Last, it imports every storage with a `BackupImport`, as a user would: the import finds those three, and none of the backups adopt converted.
- `adopt-faults`: `migrate_test.go`. `adopt --all` crashed at create-instance and in the handover, checked between the crashes, and resumed.
- `adopt-partial`: `adopt_partial_test.go`. adopt's refusals (a foreign Instance, a Secret copy with other data), `--continue-on-error`, and `finalize --drop-unadopted`, after which the dropped database keeps running with its data, Secrets and backups.

Every lane that plans pins the PostgreSQL provider with `--provider`, at `E2E_PG_PROVIDER` (by default the release `pgProviderVersion` names), and every lane that adopts PostgreSQL checks the postgres user's tables stay in `public` (openeverest/provider-percona-postgresql#152).

```go
func TestSwitch(t *testing.T) {
	framework.Lane(t, cfg, "switch") // skips unless E2E_LANE=switch
	ctx := context.Background()
	require.NoError(t, installation.WaitReady(ctx, cluster, 10*time.Minute))

	writers := framework.StartWriters(ctx, cluster, installation.Databases, t.Name(), 2*time.Second)
	t.Cleanup(func() { writers.Stop() })
	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	before := framework.Capture(ctx, t, cluster, installation.Databases, installation.Rows, cfg.Artifacts)

	res, err := newTool(t).Run(ctx, "switch", "--namespace", "everest")
	// For interrupt-resume: RunEnv(ctx, []string{framework.FaultEnv("crash-mid:switch/<step>")}, ...), then Run again.
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, res.String())

	require.NoError(t, writers.WaitWrites(ctx, 2*time.Minute))
	stats := writers.Stop()
	// Logs every database's outages; fails those over the phase's budget.
	framework.CheckOutages(t, installation.Databases, stats, func(d *framework.Database) framework.Budget {
		// A single-node database is down while its pod rolls; nothing else may fail.
		return framework.Budget{Outage: 90 * time.Second, ErrorRate: 0.5}
	})
	require.NoError(t, framework.VerifyWrites(ctx, cluster, installation.Databases, stats))
	framework.AssertUnchanged(ctx, t, before, framework.Kept{Identity: true, Credentials: true, Rows: true},
		framework.Allow{Group: "operators.coreos.com", Namespace: "everest", Why: "switch removes v1's OLM subscriptions"},
		// ...every change the phase is expected to make, and nothing else.
	)
}
```

- `Capture` takes the state just before the phase.
- `AssertUnchanged` fails on every change to what `Kept` says a database keeps, and on every object created, deleted, replaced or changed that no `Allow` allows. An `Allow` matches by group, kind, namespace and name (`path.Match` patterns). It can be narrowed to some changes and to some parts (which, alone, allow only `Changed`) (`PartSpec`, `PartLabels`, `PartAnnotations`, `PartOwnerReferences`, `PartFinalizers`).

Tests of a lane share one installation and run in file order. A scenario that changes it must either undo the change in `t.Cleanup`, as `TestAssessBlocksPausedDatabase` does, or run last in its lane.
