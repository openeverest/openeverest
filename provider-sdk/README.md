# provider-sdk

CLI tool for scaffolding and extending [OpenEverest](https://github.com/openeverest) providers
— databases, caches, message queues, object storage, model-serving runtimes, and anything else
fronted by a Kubernetes operator.

It is the Go module `github.com/openeverest/openeverest/provider-sdk/v2`, released with every OpenEverest core at the same version, together with the `provider-runtime/v2`, `api/v2` and `backupstorageclasses/v2` modules a provider links. It moved here from [openeverest/provider-sdk](https://github.com/openeverest/provider-sdk), which keeps its earlier history and releases up to v0.

## Installation

```bash
go install github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk@latest
```

Or without installing globally:

```bash
go run github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk@latest init
```

## Quick Start

```bash
provider-sdk init \
  --name my-database \
  --module github.com/my-org/provider-my-database
```

Or run interactively (you will be prompted for each value):

```bash
provider-sdk init
```

## Documentation

| | |
|---|---|
| **[Tutorial](TUTORIAL.md)** | **Start here.** Build a working provider end to end, in about an hour. |
| [Provider development guide](PROVIDER_DEVELOPMENT.md) | Reference for everything: components, versions, topologies, the UI schema, the provider interface, RBAC, backups, releasing. |
| [provider-example](https://github.com/openeverest/provider-example) | The smallest complete provider, commented to be read. |
| [provider-percona-server-mongodb](https://github.com/openeverest/provider-percona-server-mongodb) | A production provider, for when you need to see the real thing. |

## Commands

| Command | Purpose |
|---|---|
| `provider-sdk init` | Scaffold a new provider project |
| `provider-sdk add component` | Add a component and its type |
| `provider-sdk add topology` | Add a deployment topology |
| `provider-sdk add backup` | Add backup and restore implementation stubs |
| `provider-sdk add backupclass` | Add a BackupClass definition |
| `provider-sdk generate` | Build the Provider CR spec from `definition/` and stamp the chart with the OpenEverest it is built against |
| `provider-sdk migrate` | Move a provider or integration built against OpenEverest up to v2.0.0-alpha.2 and provider-sdk v0 onto these modules and the v1 API versions; see [Migrating](PROVIDER_DEVELOPMENT.md#migrating-from-provider-sdk-v0--openeverest-v200-alphax) |
| `provider-sdk verify` | Check the chart is stamped and grants what the provider needs to start, and that the provider release agrees in the chart and the binary; with `--release`, that it is built against a released OpenEverest; with `--version`, that it is that release; with `--image`, that the image the chart deploys is built against the same OpenEverest |

Each command prints its own flags with `--help`. `generate` and `verify` are normally invoked
through `make generate` and `make verify`, which run them as `go tool provider-sdk`, built
with the provider's module and thus the OpenEverest core it requires.

provider-sdk is the only tool of a scaffolded provider's `go.mod`. The development tools,
controller-gen, yq and golangci-lint, are pinned in a separate `tools/go.mod`, which the
Makefile runs as `go tool -modfile=tools/go.mod <tool>`: their dependencies never raise the
versions the provider builds with.

## Working on the SDK itself

```bash
make build      # build to ./bin/provider-sdk
make test       # run unit tests
make generate   # regenerate the committed copies of the chart templates generate writes
make test-helm  # run their helm-unittest suites (installs the plugin into ./bin)
make check-release  # before tagging: check go.mod and the scaffold require a released OpenEverest
```

provider-sdk is a library, so every provider requiring a release of it inherits the OpenEverest
core that release requires. Between releases `main` may require a commit of OpenEverest's `main`
branch (a pseudo-version); before tagging, pin `go.mod` and `internal/scaffold/_template/go.mod.tmpl`
to an OpenEverest tag. The release workflow refuses a tag that requires a pseudo-version or
replaces OpenEverest.

The scaffolding engine lives in `internal/scaffold/`, with the project template it emits under
`internal/scaffold/_template/` (embedded into the binary; the leading underscore keeps the Go
toolchain from compiling it). The Provider CR generator lives in `internal/generate/`.

[`internal/scaffold/_template/README.md`](internal/scaffold/_template/README.md) is the
standard README for every OpenEverest provider, and the canonical copy: iterate on it here,
then apply it to the provider repositories. It is written for three audiences in order —
platform users, operators, contributors — and leads with the fact that a provider is not
standalone. The *Capabilities* tables deliberately reuse the same wording everywhere so
providers stay comparable; rows that make no sense for a technology are deleted rather than
marked unsupported.
