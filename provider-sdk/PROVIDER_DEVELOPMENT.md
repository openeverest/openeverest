# Provider development guide

Reference for building an OpenEverest provider: what you declare, what you implement, and
how you ship it.

**New to providers?** Read [Conceptual model](#conceptual-model) below — it is five minutes and
the rest of this document assumes it. Then work through the [tutorial](TUTORIAL.md), which
builds a working provider end to end in about an hour. Come back here when you need a
specific answer.

Apart from the concepts, the sections below are independent. Read the one you need; nothing
requires the previous one.

## Where things are

| | |
|---|---|
| [Tutorial](TUTORIAL.md) | Build your first provider, start to finish |
| [provider-example](https://github.com/openeverest/provider-example) | The smallest complete provider, commented to be read |
| [provider-percona-server-mongodb](https://github.com/openeverest/provider-percona-server-mongodb) | A production provider: sharding, backups, monitoring |
| This guide | Everything else |

## Contents

**Concepts**
- [Conceptual model](#conceptual-model)
- [How a provider runs](#how-a-provider-runs)
- [Project structure](#project-structure)

**Declare what your provider offers**
- [Scaffold the project](#scaffold-the-project)
- [Define components](#define-components)
- [Define versions](#define-versions)
- [Define topologies](#define-topologies)
- [Define parameter types](#define-parameter-types)
- [Configure the UI schema](#configure-the-ui-schema)
- [Declare monitoring support](#declare-monitoring-support)
- [Support stopping instances](#support-stopping-instances)

**Implement it**
- [Implement the provider interface](#implement-the-provider-interface)
- [Configure RBAC](#configure-rbac)
- [Add backup and restore support](#add-backup-and-restore-support)

**Ship it**
- [Generate, run and test](#generate-run-and-test)
- [Release and publish](#release-and-publish)
- [Define presets](#define-presets)
- [Define secrets and configmaps](#define-secrets-and-configmaps)

**Reference**
- [Provider SDK CLI](#provider-sdk-cli-reference)
- [Migrating from provider-sdk v0 / OpenEverest v2.0.0-alpha.x](#migrating-from-provider-sdk-v0--openeverest-v200-alphax)

---

## Conceptual model

OpenEverest gives users one API for every data service: the `Instance` custom resource. A
**Provider** is the piece that knows what a particular technology needs. It declares *what*
can be deployed — components, versions, topologies, parameters — and implements *how* an
Instance spec becomes running infrastructure.

Most providers translate the Instance into the custom resources of a database operator, and
that is the case this guide assumes throughout. It is not a requirement: a provider can create
Kubernetes objects directly, which is what
[provider-example](https://github.com/openeverest/provider-example) does. Either way the
contract is identical.

### Key Concepts

| Concept | Description | Example (MongoDB) |
|---------|-------------|-------------------|
| **Component** | A role within a deployment | `engine`, `proxy`, `configServer`, `backupAgent` |
| **Component Type** | The software a component runs | `mongod`, `backup` |
| **Topology** | A deployment architecture: a distinct set of components, or a distinct way of wiring them | `replicaSet`, `sharded` |
| **Component version** | A release of one component type, and the image that implements it | `8.0.12-4` (mongod), `2.11.0` (backup) |
| **Version bundle** | A named set of component versions known to work together. This is the "version" users pick, as `spec.version` on the Instance | `8.0.12` |
| **Provider Interface** | The Go interface you implement | `Validate`, `Sync`, `Status`, `Cleanup` |

**Component version** and **version bundle** are easy to confuse and worth separating now.
Users do not choose a mongod release and a backup-agent release; they choose one bundle, and
the runtime expands it into a concrete version per component before your code runs. See
[Define versions](#define-versions).

### How It Fits Together

```
User creates an Instance CR
        │
        ▼
Provider Runtime receives the Instance
        │
        ▼
Your Provider implementation:
  1. Validate() - validates the Instance spec
  2. Sync()     - creates/updates operator CRs
  3. Status()   - reads operator status → Instance status
  4. Cleanup()  - deletes operator resources on Instance deletion
```

### Component Names vs Component Types

This distinction is important:

- **Component names** are logical roles within your provider (e.g., `engine`,
  `proxy`, `configServer`). Multiple components can share the same type.
- **Component types** define what software runs (e.g., `mongod`). Types have
  version catalogs with container images.

For example, in a sharded MongoDB deployment, both `engine` and `configServer`
components use the `mongod` type — they run the same software but serve
different roles.

---

## How a provider runs

A provider is its own program, not a plugin loaded into OpenEverest. It ships as a container
image and a Helm chart, and runs as a Deployment beside the core:

```mermaid
flowchart TB
    U([User, UI or CLI]) -->|creates| API[OpenEverest API server]
    API -->|persists| I["Instance<br/>core.openeverest.io"]
    API -->|admission webhook| ADM
    subgraph P["your provider (a Deployment)"]
        ADM[webhook server]
        REC[reconciler]
    end
    I -.->|watch| REC
    REC -->|Sync| R[("operator CRs, or<br/>Kubernetes objects")]
    REC -->|Status| I
    PCR["Provider CR<br/>(generated from definition/)"] -.->|read by| API
    PCR -.->|read by| REC
```

Installing the chart puts two things in the cluster: the Deployment, and a `Provider` custom
resource generated from your `definition/` directory. That `Provider` is how the rest of the
platform learns what you offer — the API server and the UI read versions, topologies and
parameter schemas from it, never from your Go code.

The provider watches every `Instance` and ignores any whose `spec.providerRef.name` is not its
own name, so several providers coexist in one cluster without knowing about each other.

The reconciler in your own binary calls your code on every reconcile: `Validate`, then
`Sync` and `Status`, or `Cleanup` on deletion. Before `Validate`, the runtime checks the
Instance against what your `Provider` declares — topology, components, versions, parameter
schemas and `supportedFields` — so `Validate` only sees Instances that already match them.

A rejected Instance keeps its phase and reports `Ready=False` with reason `ValidationFailed`
and the errors as `field: detail`, with `Stalled=True`. `kubectl wait --for=condition=Ready`,
Argo CD and Flux all read these. It is checked again when the Instance or the `Provider`
changes. Return errors with field paths that make sense to the person who wrote the Instance.

The same checks also run in an [admission webhook](#admission) your provider serves, so
while it is running a bad spec is rejected before it is stored, whoever writes it.

---

## Project structure

```
definition/                          # ← YOU EDIT THESE
  provider.yaml                      # Provider name and identity, component→type mapping, type kinds, lifecycle support
  versions.yaml                      # Component type version/image catalog
  monitoring.yaml                    # Monitoring contract (optional)
  types.go                           # Shared Go types (e.g. TopologyType)
  components/
    types.go                         # Component parameter types (Parameters structs)
  topologies/
    <topology-name>/
      topology.yaml                  # Topology config + UI schema
      types.go                       # Topology-specific parameter types
  backupclasses/                     # BackupClass definitions (optional)
    <class-name>/
      class.yaml                     # BackupClass metadata, limits, schema refs
      ui.yaml                        # UI rendering hints
      types.go                       # Backup/restore/PITR parameter types
  secrets/                           # Secret type definitions (optional)
    <secret-name>/
      definition.yaml                # Secret schema configuration
      ui.yaml                        # UI rendering hints
      types.go                       # Secret data schema types
  configmaps/                        # ConfigMap type definitions (optional)
    <configmap-name>/
      definition.yaml                # ConfigMap schema configuration
      ui.yaml                        # UI rendering hints
      types.go                       # ConfigMap data schema types

internal/                            # ← YOU IMPLEMENT THESE
  provider/
    provider.go                      # ProviderInterface methods (Sync/Status/Cleanup)
    validate.go                      # Validate, and its table test in validate_test.go
    rbac.go                          # Kubebuilder RBAC markers
  common/
    spec.go                          # Component name/type constants

charts/<provider-name>/              # ← GENERATED (mostly)
  Chart.yaml                         # `generate` writes the openeverest.io/contract-version annotation
  Makefile                           # Stamps chart version/image + resolves deps at release time
  generated/
    provider-spec.yaml               # Generated from definition/ by `provider-sdk generate`
    rbac-rules.yaml                  # Generated from rbac.go by `make manifests`
    backupclasses/                   # Generated BackupClass manifests (optional)
  templates/                         # Helm chart templates (edit if needed)
    _openeverest_contract.tpl        # Generated helpers: the OpenEverest stamp and its check
    openeverest-compat-check.yaml    # Generated: refuses to install on an OpenEverest that does not serve the stamp

.github/workflows/                   # ← CI/CD (standardized)
  ci.yaml                            # Lint, unit tests and integration tests on PRs
  integration-test.yaml              # Reusable workflow called by ci.yaml
  build.yaml                         # Build the provider image (push to main + tags)
  release.yaml                       # Tag-driven release: OCI chart + GitHub release
.github/dependabot.yml               # Operator version bumps (set the Go module in the TODO), and the tools

tools/                               # ← DEVELOPMENT TOOLS
  go.mod, go.sum                     # controller-gen, yq, golangci-lint: `go tool -modfile=tools/go.mod <tool>`

dev/                                 # ← LOCAL DEV (Tilt)
  Tiltfile                           # Provider dev workflow (installs core + builds provider)
  .env.example                       # Tilt configuration template
  k3d_config.yaml                    # Local k3d cluster definition
  provider.Dockerfile                # `dev` image target used by Tilt live-update
  resources/                         # SeaweedFS + BackupStorage manifests (optional)
```


---

## Scaffold the project

Before defining components, topologies, or implementing the provider interface,
scaffold a new provider project using the `provider-sdk init` command.

### Using the CLI

```bash
provider-sdk init \
  --name my-database \
  --module github.com/my-org/provider-my-database
```

Or run interactively — you will be prompted for each value:

```bash
provider-sdk init
```

### Flags

| Flag | Description | Default |
|------|-------------|---------|
| `--name` | Provider name (e.g., `my-database`) | — (required) |
| `--module` | Go module path (e.g., `github.com/my-org/provider-my-database`) | — (required) |
| `--api-group` | Operator API group (optional, used as RBAC hint) | — |
| `--resource` | Operator resource, plural (optional, used as RBAC hint) | — |
| `--output-dir`, `-o` | Output directory | `./provider-<name>` |
| `--non-interactive` | Fail instead of prompting for missing values | `false` |

### The Provider Name and the Project Name

A provider has two names, and scaffolding derives the second from the first.

`--name` is the **provider** — the technology, `my-database`. It names the
`Provider` CR, and it is what users write on an Instance:

```yaml
spec:
  providerRef:
    name: my-database
```

The **project** is `provider-my-database`. It names the repository, the Helm
chart, the container image and the provider's own Deployment — everything built
*around* the provider, as opposed to the provider itself. Either form of
`--name` is accepted, since the two differ by exactly that prefix.

The provider name appears in three files, which must always agree:

| Where | Value |
|-------|-------|
| `definition/provider.yaml` → `name` | `my-database` |
| `internal/common/spec.go` → `ProviderName` | `my-database` |
| `charts/provider-my-database/values.yaml` → `provider.name` | `my-database` |

The runtime looks its own `Provider` CR up by `common.ProviderName`, so if they
disagree the provider silently reconciles nothing.

### Display name, description, vendor and icon

`definition/provider.yaml` also says how OpenEverest shows the provider. The
fields are published on the `Provider` CR, so the UI can show the provider's
name and icon without plugin-hub or internet access:

```yaml
name: my-database
displayName: My Database               # spec.displayName, at most 63 characters
description: Deploys and manages My Database clusters.  # spec.description, at most 1024
vendor: My Company                     # spec.vendor, at most 63 characters
icon: icon.png                         # inlined as spec.iconData
```

All four are optional, and a field you leave out stays out of the `Provider`;
clients fall back to `name`.

`icon` is a path to an image file in the provider repository, relative to the
definition directory: `icon.png` is `definition/icon.png`, and
`../assets/icon.png` is `assets/icon.png` at the repository root. The image
must be a **square PNG or WebP of at most 16 KiB** (16384 bytes); SVG is not
accepted, as an SVG can carry script. `provider-sdk generate` inlines it as a
`data:image/png;base64,…` or `data:image/webp;base64,…` URL, the format of
the hub catalog's `iconData`. It never resizes or converts an icon: one that
does not fit fails `generate` with an error naming the file and the problem.

---

## Define components

Components are the building blocks of your provider. Each component represents
a logical part of the database deployment.

### Using the CLI

```bash
# The init command creates one component ("engine") automatically.
# Add more components:
provider-sdk add component --name backupAgent --type backup
provider-sdk add component --name proxy --type mongod
provider-sdk add component --name configServer --type mongod

# Optionally declare the kind of a component type (see below):
provider-sdk add component --name engine --type mongod --kind mongodb
```

### Manual Editing

Edit `definition/provider.yaml`:

```yaml
# The name of the Provider CR. See Step 1.
name: my-database

# The topology the provider runs for an Instance that names none.
# See "Define topologies".
defaultTopology: replicaSet

components:
  engine:
    type: mongod
  configServer:
    type: mongod          # Same type as engine — different role
  proxy:
    type: mongod
  backupAgent:
    type: backup

# Optional: the kind of each component type, the shared classification of the
# software it runs. Databases use OpenTelemetry db.system.name values.
componentTypes:
  mongod:
    kind: mongodb
  backup:
    kind: percona-backup-mongodb
```

`componentTypes.<type>.kind` is published as `Provider.spec.componentTypes.<type>.kind`.
Monitoring classes filter on it, and every type you declare in `monitoring.yaml` needs one
(see [Declare monitoring support](#declare-monitoring-support)). Version catalogs stay in
`versions.yaml`.

### What Gets Updated

When you add a component (via CLI or manually), these files need to be in sync:

| File | What to add |
|------|-------------|
| `definition/provider.yaml` | Component entry under `components:` (and the type's `kind` under `componentTypes:`, optional) |
| `definition/versions.yaml` | Component type entry if new type |
| `definition/components/types.go` | `Parameters` struct if component accepts parameters |
| `internal/common/spec.go` | Constants for component name and type |

The `provider-sdk add component` command updates all four files automatically.

---

## Define versions

All version information lives in `definition/versions.yaml`. It has two
related sections: the **component version catalog** and **version bundles**.

### Component Version Catalog

The catalog maps each component type to the list of versions it supports.
This is the source of truth for what can be installed.

```yaml
componentTypes:
  mongod:
    defaultVersion: "8.0.12-4"     # Names the default entry below
    versions:
    - version: "8.0.12-4"
      image: percona/percona-server-mongodb:8.0.12-4
    - version: "7.0.18-11"
      image: percona/percona-server-mongodb:7.0.18-11
    - version: "6.0.21-18"
      image: percona/percona-server-mongodb:6.0.21-18
  backup:
    defaultVersion: "2.11.0"
    versions:
    - version: "2.11.0"
      image: percona/percona-backup-mongodb:2.11.0
```

**Rules:**
- Each component type must have at least one version
- Each type's `defaultVersion` must name one of its version entries
- Images should be fully qualified (registry/repository:tag)
- Add new versions when operator releases are available

### Version Bundles

Version bundles are curated sets of component versions that are known to be
mutually compatible. Users set a single `spec.version` field on an Instance
instead of specifying versions for every component individually.

Bundles are defined in the same `definition/versions.yaml` file, under a
top-level `versions:` key, with the default named by a sibling
`defaultVersion:` key:

```yaml
defaultVersion: "8.0.12"               # Used when spec.version is omitted
versions:
- name: "8.0.12"                       # Bundle name — shown to users
  components:
    engine: "8.0.12-4"
    configServer: "8.0.12-4"
    proxy: "8.0.12-4"
    backupAgent: "2.11.0"
- name: "8.0.8"
  components:
    engine: "8.0.8-3"
    configServer: "8.0.8-3"
    proxy: "8.0.8-3"
    backupAgent: "2.9.1"
```

**How bundles are resolved**

The provider-runtime resolves bundles in the reconciler before calling your
`Sync()` method. Your `Sync()` code always sees fully-resolved component
versions and does not need to handle bundle logic itself.

Resolution order for each component's version:

1. `ComponentSpec.Version` — explicitly set by the user on that component (wins)
2. Version bundle — from `spec.version` or the default bundle
3. Per-type `defaultVersion` in the catalog — fallback if no bundle applies

The reconciler operates on a **deep copy** of the Instance. The stored spec in
etcd is never mutated, so the user's original intent is always preserved.

**Rules:**
- The top-level `defaultVersion` must name one of the bundles
- Every component name and version referenced in a bundle must exist in
  `provider.yaml` and in the corresponding `componentTypes` catalog
  respectively — `provider-sdk generate` validates this at build time
- Bundle names are arbitrary strings but should follow a human-friendly
  convention (e.g., the operator's minor version)
- You do not need to include optional components (e.g., `backupAgent`) in
  a bundle; the user can still specify their version explicitly

**Adding a new bundle when a new operator version is released**

1. Add the new component versions to `componentTypes` in `versions.yaml`
2. Add a new bundle entry under `versions:` referencing those new versions
3. Point the top-level `defaultVersion` at the new bundle
4. Run `make generate` — the generator validates all bundle references and
   emits the updated `Provider` CR spec

**Accessing bundle info in your provider code**

You normally do not need to interact with bundles directly in `Sync()` —
versions are already resolved for you. However, if you need to inspect the
resolved version of a component, read it from the Instance spec as usual:

```go
func (p *Provider) Sync(c *controller.Context) error {
    engine := c.Instance().Spec.Components["engine"]
    // engine.Version is already resolved from the bundle (e.g., "8.0.12-4")
    // engine.Image is empty unless the user explicitly overrode it

    spec, err := c.ProviderSpec()
    if err != nil {
        return err
    }
    // Resolve the image from the catalog using the resolved version:
    image := controller.GetImageForVersion(spec, "engine", engine.Version)
    // Or fall back to the default image if Version is somehow still empty:
    image = controller.GetDefaultImageForComponent(spec, "engine")
    // ...
}
```

---

## Define topologies

Topologies define deployment architectures — which components are used together
and how they're configured.

### Using the CLI

```bash
# The init command creates one topology automatically.
# Add more topologies:
provider-sdk add topology --name replicaSet
provider-sdk add topology --name sharded
```

### Default topology

A provider with topologies must set `defaultTopology` in `definition/provider.yaml` to the one it
runs for an Instance that sets no `spec.topology.type`, and your `Sync` must fall back to the same
one. `provider-sdk add topology` sets it to the first topology you add.

The UI pre-selects it when a user creates an Instance, whose topology can't be changed later, and
edits an Instance that names no topology with its form. So `provider-sdk generate` fails when:

- `defaultTopology` is not set, also with a single topology;
- it names a topology that does not exist;
- it has no form (`ui.sections` in its `topology.yaml`), unless none of the topologies has one.

### Topology YAML Structure

Each topology lives in `definition/topologies/<name>/topology.yaml`:

```yaml
# config section: defines the topology structure
config:
  # Optional: reference a Go type for topology parameters
  parametersSchema: ShardedTopologyParameters

  # List which components this topology uses
  components:
    engine:
      defaults:
        replicas: 3                    # Default value for this topology
    proxy: {}                          # Required, no defaults
    configServer: {}                   # Required, no defaults
    backupAgent:
      optional: true                   # User can choose to enable/disable

# ui section: rendering hints for the frontend form
ui:
  sections:
    basicInfo:
      label: Basic Information
      description: Provide the basic information for your new database.
      components:
        version:
          uiType: select
          path: spec.version
          fieldParams:
            label: Database Version
    resources:
      label: Resources
      description: Configure the resources for your cluster.
      components:
        numberOfNodes:
          path: spec.components.engine.replicas
          uiType: number
          fieldParams:
            label: Number of nodes per shard
          validation:
            min: 1
            max: 7
  sectionsOrder:
  - basicInfo
  - resources
```

### Component Options in Topologies

| Field | Description |
|-------|-------------|
| `defaults.replicas` | Default replica count for this topology |
| `optional: true` | Component can be enabled/disabled by the user |
| `supportedFields` | OpenAPI schema of the component fields the provider honours in this topology; a field it does not declare is rejected |
| `{}` | Required component with no special defaults |

### Offering a Choice of Component Type

An Instance's `spec.components.<name>.type` must be the type `provider.yaml`
declares for that component, unless the topology lets the user choose. To offer
a choice, declare `type` in the component's `supportedFields` and list the
choices as its `enum`:

```yaml
# definition/topologies/<topology>/topology.yaml
config:
  components:
    proxy:
      supportedFields:
        properties:
          type:
            enum: [haproxy, proxysql]
          replicas:
            minimum: 1
```

The runtime then accepts any type in the enum, or without an enum any key of
`componentTypes`, and checks the component's `version` against the chosen
type's versions. An Instance that does not set `spec.topology.type` can only
use the declared type.

- Every type in the enum must be a key of `componentTypes` in `versions.yaml`,
  with its own versions and images.
- `supportedFields` is an allow-list: once a component declares it, any field
  it leaves out is rejected. List every field the component honours, as
  `replicas` is here.
- `Sync` must handle each choice. An empty `type` means the declared one.
  `GetImageForVersion` and `GetDefaultImageForComponent` look the image up
  under the declared type, so pick it from the chosen type's catalog instead.
  Version bundles name versions of the declared type, so when the user picks
  another type without setting `version`, use that type's `defaultVersion`.
- A [select](#select-field) offering the types must list only values in the
  enum. The two declare the same list; keep them in step.

```yaml
proxyType:
  uiType: select
  path: spec.components.proxy.type
  fieldParams:
    label: Proxy type
    options:
    - label: HAProxy
      value: haproxy
    - label: ProxySQL
      value: proxysql
```

### Topology Parameter Types

If a topology needs parameters beyond component specs (e.g., number
of shards), create a Go type:

```go
// In definition/topologies/sharded/types.go
package sharded

type ShardedTopologyParameters struct {
    // NumShards is the number of shards.
    // +kubebuilder:validation:Minimum=1
    // +optional
    NumShards int32 `json:"numShards,omitempty"`
}
```

Then reference it in topology.yaml:

```yaml
config:
  parametersSchema: ShardedTopologyParameters
```

The `provider-sdk generate` command converts the Go struct to an OpenAPI schema
and embeds it in the Provider CR. See [Schema markers](#schema-markers) for
the constraints it can carry.

**Accessing topology parameters in your provider:**

```go
func (p *Provider) Sync(c *controller.Context) error {
    var params sharded.ShardedTopologyParameters
    if c.TryDecodeTopologyParameters(&params) {
        numShards := params.NumShards
        // Use the topology parameters...
    }
    // ...
}
```

---

## Define parameter types

Custom types allow you to extend the Instance spec with provider-specific fields.

### Component Parameters

If a component needs fields beyond the standard `replicas`, `resources`, `storage`,
and `version`, define a `Parameters` struct:

```go
// In definition/components/types.go
package components

type MongodParameters struct {
    // WiredTigerCacheSizeGB sets the WiredTiger cache size.
    WiredTigerCacheSizeGB float64 `json:"wiredTigerCacheSizeGB,omitempty"`
}
```

Then reference it in `provider.yaml`:

```yaml
components:
  engine:
    type: mongod
    parametersSchema: MongodParameters
```

### Schema markers

`provider-sdk generate` builds parameter schemas with controller-gen's parser,
so a parameter type behaves exactly like a CRD type:

- Doc comments become `description`s.
- `+kubebuilder:validation:` markers become constraints: `Minimum`, `Maximum`,
  `Enum`, `Pattern`, `MinLength`, `MaxLength`, `MinItems`, `MaxItems`,
  `Required`/`Optional` and `XValidation` (CEL). `+kubebuilder:default` sets
  a default the form can pre-fill.
- A field is required unless it has `omitempty` or `+optional`.

The runtime enforces the schema before every `Sync()`, and rejects fields the
schema does not declare, so a misspelt parameter is an error rather than a
silent no-op. The UI checks the same schema as the user types.

CEL rules may use only the standard CEL library, because that is all the UI
evaluates. `generate` rejects a rule that calls a Kubernetes CEL library, such
as `quantity()`, `isURL()` or `format.*`.

```go
// +kubebuilder:validation:XValidation:rule="!has(self.cacheSizeGB) || self.cacheSizeGB <= 64",message="cacheSizeGB must be at most 64"
type MongodParameters struct {
    // CacheSizeGB is the WiredTiger cache size, in gigabytes.
    // +kubebuilder:validation:Minimum=1
    // +optional
    CacheSizeGB *int32 `json:"cacheSizeGB,omitempty"`
}
```

### Shared Types

Define provider-wide types in `definition/types.go`:

```go
package definition

type TopologyType string

const (
    TopologyTypeReplicaSet TopologyType = "replicaSet"
    TopologyTypeSharded    TopologyType = "sharded"
)
```

---

## Configure the UI schema

The UI schema in each `topology.yaml` tells the OpenEverest frontend how to
render the Instance creation/edit form.

### Sections

Sections are logical groupings (typically form steps). Each section has:

| Property | Type | Description |
|----------|------|-------------|
| `label` | string | Display name |
| `description` | string | Section description |
| `components` | object | Component or ComponentGroup definitions |
| `componentsOrder` | array | Optional display order of components |

```yaml
resources:
  label: Basic Info
  description: Provider the basic information for your DB.
  components:
    version: { ... }
  componentsOrder:
    - version
```

Sections render as steps in a multi-step form:

```
  ① Basic Info       ② Resources        ③ Advanced
  ─────●─────────────────○─────────────────○──────
 ┌──────────────────────────────────────────────┐
 │ Basic Info                                   │
 │ Provide the basic information for your DB.   │
 │                                              │
 │  ┌────────────────────────────────────────┐  │
 │  │ Database Version       [8.0.12     ▾]  │  │
 │  └────────────────────────────────────────┘  │
 │                                              │
 │                              [ Next → ]      │
 └──────────────────────────────────────────────┘
```

### UI Types

Each component has a `uiType` that determines how it renders.

| `uiType` | Description |
|-----------|-------------|
| `number` | Numeric input |
| `select` | Dropdown selector |
| `text` | Text input |
| `hidden` | Not displayed, value excluded from form and API payload |
| `group` | Groups components |

### Components (Single Fields)

A **Component** is a single form field:

| Property | Type | Description |
|----------|------|-------------|
| `uiType` | string | `number`, `select`, `text`, `hidden` |
| `path` | string | Dot-notation path in Instance spec (e.g. `spec.components.engine.replicas`) |
| `fieldParams` | object | Field configuration (see each type below) |
| `validation` | object | Validation rules (see [Validation](#validation)) |

#### Number Field

```
┌──────────────────────────────────┐
│ Number of nodes                  │
│ ┌────────────────────────┐       │
│ │ 3                    ↕ │       │
│ └────────────────────────┘       │
└──────────────────────────────────┘
```

```yaml
numberOfNodes:
  uiType: number
  path: spec.components.engine.replicas
  fieldParams:
    label: Number of nodes
    defaultValue: 3
    step: 1
    modes:
      edit:
        disabled: true
  validation:
    min: 1
    max: 7
```

Supported `fieldParams`:

| Param | Type | Description |
|-------|------|-------------|
| `label` | string | Field label |
| `defaultValue` | number | Initial value |
| `step` | number | Increment/decrement step (e.g. `0.1`) |
| `badge` | string | Unit label shown next to the input (e.g. `"Gi"`, `"cores"`) |
| `badgeToApi` | bool | When `true`, appends `badge` to the value sent to the API (e.g. `4` → `"4Gi"`) |
| `disabled` | bool | Field is non-interactive |
| `modes` | object | Per-mode overrides (see [Mode-Aware Overrides](#mode-aware-overrides)) |

#### Select Field

```
┌──────────────────────────────────┐
│ Database Version                 │
│ ┌──────────────────────────┐     │
│ │ 8.0.12                 ▾ │     │
│ └──────────────────────────┘     │
└──────────────────────────────────┘
```

```yaml
version:
  uiType: select
  path: spec.version
  fieldParams:
    label: Database Version
    optionsPath: spec.versions
    optionsPathConfig:
      labelPath: "name"
      valuePath: "name"
    modes:
      edit:
        disabled: true
  validation:
    required: true
```

Supported `fieldParams`:

| Param | Type | Description |
|-------|------|-------------|
| `label` | string | Field label |
| `defaultValue` | string | Pre-selected value |
| `options` | array | Inline options: `[{ label, value }]` |
| `optionsPath` | string | Path in the Provider spec to load options from |
| `optionsPathConfig` | object | Maps object fields to label/value: `{ labelPath, valuePath, defaultValuePath }` |
| `displayEmpty` | bool | Adds an empty "None" option for optional fields |
| `disabled` | bool | Field is non-interactive |
| `modes` | object | Per-mode overrides (see [Mode-Aware Overrides](#mode-aware-overrides)) |

`optionsPathConfig.defaultValuePath` names a Provider spec field whose value the
UI pre-selects. You rarely write it yourself: when `optionsPath` points at a
version list (`spec.versions` or `spec.componentTypes.<type>.versions`) and the
list declares a default in `versions.yaml`, `generate` injects the matching
`defaultValuePath` (`spec.defaultVersion` /
`spec.componentTypes.<type>.defaultVersion`) automatically. An explicitly
authored value is left untouched.

#### Text Field

```
┌──────────────────────────────────┐
│ Configuration                    │
│ ┌────────────────────────────┐   │
│ │ operationProfiling:        │   │
│ │   mode: slowOp             │   │
│ │                            │   │
│ └────────────────────────────┘   │
└──────────────────────────────────┘
```

```yaml
configuration:
  uiType: text
  path: spec.components.engine.config
  fieldParams:
    label: Configuration
    placeholder: |
      operationProfiling:
        mode: slowOps
    multiline: true
    minRows: 3
    maxRows: 8
```

Supported `fieldParams`:

| Param | Type | Description |
|-------|------|-------------|
| `label` | string | Field label |
| `defaultValue` | string | Initial value |
| `placeholder` | string | Placeholder text shown when empty |
| `multiline` | bool | Renders a textarea instead of a single-line input |
| `minRows` | number | Minimum visible rows (when `multiline: true`) |
| `maxRows` | number | Maximum visible rows before scrolling |
| `disabled` | bool | Field is non-interactive |
| `modes` | object | Per-mode overrides (see [Mode-Aware Overrides](#mode-aware-overrides)) |

#### Hidden Field

```yaml
internalId:
  uiType: hidden
  path: spec.internalId
```

Not rendered. Value excluded from the form and API payload.

### ComponentGroups (Nested Fields)

Set `uiType: group` to group multiple components together.

Supported properties:

| Property | Type | Description |
|----------|------|-------------|
| `uiType` | string | Must be `group` |
| `groupType` | string | `line` (horizontal layout) or `accordion` (collapsible) |
| `label` | string | Group label (displayed differently per `groupType`) |
| `description` | string | Group description |
| `components` | object | Nested components or groups |
| `componentsOrder` | array | Optional display order |

**Line group** — renders children horizontally:

```yaml
resources:
  label: "Resources"
  uiType: group
  groupType: line
  components:
    cpu:
      uiType: number
      path: spec.components.engine.resources.limits.cpu
      fieldParams:
        label: CPU
        defaultValue: 1
    memory:
      uiType: number
      path: spec.components.engine.resources.limits.memory
      fieldParams:
        label: Memory
        defaultValue: 4
        badge: "Gi"
        badgeToApi: true
  componentsOrder:
    - cpu
    - memory
```

```
┌─ Resources ─────────────────────────────┐
│  ┌──────────────┐  ┌──────────────┐     │
│  │ CPU          │  │ Memory       │     │
│  │ ┌────────┐   │  │ ┌────────┐   │     │
│  │ │ 1    ↕ │   │  │ │ 4    ↕ │Gi │     │
│  │ └────────┘   │  │ └────────┘   │     │
│  └──────────────┘  └──────────────┘     │
└─────────────────────────────────────────┘
```

**Accordion group** — renders as a collapsible panel:

```
┌─ ▶ Advanced Settings ───────────────────────┐
└─────────────────────────────────────────────┘

┌─ ▼ Advanced Settings ───────────────────────┐
│                                             │
│  Storage class                              │
│  ┌───────────────────────────────────┐      │
│  │ local-path                      ▾ │      │
│  └───────────────────────────────────┘      │
│                                             │
│  Configuration                              │
│  ┌───────────────────────────────────┐      │
│  │ operationProfiling:               │      │
│  │   mode: slowOp                    │      │
│  └───────────────────────────────────┘      │
└─────────────────────────────────────────────┘
```

### Path and ID References

Each component must have either `path` or `id` (not both):

- **`path`** — dot-notation location in the Instance spec. The value is included in the API payload.
- **`id`** — custom identifier for fields that should **not** be submitted but are needed for validation or conditional rendering.

```yaml
# path — value is stored in the Instance spec
nodes:
  uiType: number
  path: spec.components.engine.replicas
  fieldParams:
    label: Number of nodes

# id — value is NOT submitted, used only for UI logic
confirmDeletion:
  uiType: text
  id: confirmDeletion
  fieldParams:
    label: Type the database name to confirm
  validation:
    celExpressions:
      - celExpr: "confirmDeletion == metadata.name"
        message: Name does not match
```

Common `path` examples:

```
spec.components.<name>.resources.limits.cpu  → CPU limit
spec.components.<name>.storage.size          → Storage size
```

### Validation

Add a `validation` object to any component. All rules are optional and
composable:

| Rule | Type | Description |
|------|------|-------------|
| `required` | bool | Field must have a value |
| `min` / `max` | number | Numeric bounds |
| `int` | bool | Must be an integer |
| `regex` | object | `pattern` + optional `message` |
| `celExpressions` | array | Cross-field rules using CEL |

```yaml
validation:
  required: true
  min: 1
  int: true
  celExpressions:
    - celExpr: "spec.components.engine.replicas % 2 == 1"
      message: "The number of nodes must be odd"
```

CEL expressions can reference any field by its `path` and `id`.
In edit mode, `original.<path>` gives the persisted value for
comparison.

### Mode-Aware Overrides

Override component behavior per mode (`new`, `edit`, `restore`, `import`).

**fieldParams-level** — presentation overrides:

```yaml
fieldParams:
  label: Database name
  modes:
    edit:
      disabled: true
```

**validation-level** — per-mode validation rules:

```yaml
validation:
  required: true
  min: 1
  modes:
    edit:
      celExpressions:
        - celExpr: "spec.sharding.shards >= original.spec.sharding.shards"
          message: Number of shards cannot be decreased
```

Mode-specific scalar rules **replace** base rules. Mode-specific
`celExpressions` are **appended** to base expressions.

### DataSource (API-Driven Select Options)

Use `dataSource` instead of inline `options` when a select field's choices come
from the OpenEverest API at runtime:

```yaml
storageClass:
  uiType: select
  dataSource:
    provider: storageClasses
  path: spec.engine.storage.class
  fieldParams:
    label: Storage class
```

Available providers: `storageClasses`. The field
auto-selects the first option, shows loading/error states, and renders an
empty-state fallback when the provider supports one. Everything else
(`validation`, `modes`, `fieldParams`) works identically to a regular select.

### Example

The YAML below produces a form that renders like this:

```
 ── Step 1: Database Version ──────────────────────────
 Provide the information about the database version
 you want to use.
┌────────────────────────────────────────────────────┐
│ Database Version                                   │
│ ┌────────────────────────────────────────────────┐ │
│ │ 8.0.12                                       ▾ │ │
│ └────────────────────────────────────────────────┘ │
└────────────────────────────────────────────────────┘

 ── Step 2: Resources ─────────────────────────────────
 Configure the resources your new database will
 have access to.
┌────────────────────────────────────────────────────┐
│ Number of nodes                                    │
│ ┌────────────┐                                     │
│ │ 3        ↕ │                                     │
│ └────────────┘                                     │
│                                                    │
│  ┌────────────┐  ┌────────────┐  ┌────────────┐    │
│  │ CPU        │  │ Memory     │  │ Disk       │    │
│  │ ┌──────┐   │  │ ┌──────┐   │  │ ┌──────┐   │    │
│  │ │ 1  ↕ │   │  │ │ 4  ↕ │Gi │  │ │ 25 ↕ │Gi │    │
│  │ └──────┘   │  │ └──────┘   │  │ └──────┘   │    │
│  └────────────┘  └────────────┘  └────────────┘    │
└────────────────────────────────────────────────────┘

 ── Step 3: Advanced configuration ────────────────────
 Configure advanced settings for your database.
┌────────────────────────────────────────────────────┐
│ Storage class                                      │
│ ┌────────────────────────────────────────────────┐ │
│ │ local-path                                   ▾ │ │
│ └────────────────────────────────────────────────┘ │
│                                                    │
│ Engine configuration                               │
│ ┌────────────────────────────────────────────────┐ │
│ │ operationProfiling:                            │ │
│ │   mode: slowOps                                │ │
│ │                                                │ │
│ └────────────────────────────────────────────────┘ │
└────────────────────────────────────────────────────┘
```

```yaml
# definition/topologies/replicaSet/topology.yaml
ui:
  sections:
    databaseVersion:
      label: "Database Version"
      description: "Provide the information about the database version you want to use."
      components:
        version:
          uiType: select
          path: spec.version
          fieldParams:
            label: "Database Version"
            optionsPath: spec.versions
            optionsPathConfig:
              labelPath: "name"
              valuePath: "name"
            modes:
              edit:
                disabled: true
          validation:
            required: true
    resources:
      label: "Resources"
      description: "Configure the resources your new database will have access to."
      components:
        nodes:
          uiType: group
          components:
            numberOfnodes:
              path: "spec.components.engine.replicas"
              uiType: number
              fieldParams:
                label: "Number of nodes"
                defaultValue: 3
              validation:
                required: true
                min: 1
                int: true
                celExpressions:
                  - celExpr: "spec.components.engine.replicas % 2 == 1"
                    message: "The number of nodes must be odd"
                modes:
                  edit:
                    celExpressions:
                      - celExpr: "!(spec.components.engine.replicas == 1 && original.spec.components.engine.replicas > 1)"
                        message: "Cannot scale down to a single node"
            resources:
              uiType: group
              groupType: line
              components:
                cpu:
                  path: "spec.components.engine.resources.limits.cpu"
                  uiType: number
                  fieldParams:
                    label: "CPU"
                    defaultValue: 1
                    step: 1
                  validation:
                    min: 0.6
                    required: true
                memory:
                  path: "spec.components.engine.resources.limits.memory"
                  uiType: number
                  fieldParams:
                    label: "Memory"
                    defaultValue: 4
                    step: 0.1
                    badge: "Gi"
                    badgeToApi: true
                  validation:
                    min: 0.512
                    required: true
                disk:
                  path: "spec.components.engine.storage.size"
                  uiType: number
                  fieldParams:
                    label: "Disk"
                    defaultValue: 25
                    badge: "Gi"
                    badgeToApi: true
                  validation:
                    min: 1
                    int: true
                    required: true
                    modes:
                      edit:
                        celExpressions:
                          - celExpr: "spec.components.engine.storage.size >= original.spec.components.engine.storage.size"
                            message: "Disk size cannot be decreased"
          componentsOrder:
            - numberOfnodes
            - resources
    advanced:
      label: "Advanced configuration"
      description: "Configure advanced settings for your database"
      components:
        storageClass:
          uiType: select
          path: spec.components.engine.storage.storageClass
          fieldParams:
            label: "Storage class"
            modes:
              edit:
                disabled: true
          validation:
            required: true
          dataSource:
            provider: storageClasses
        configuration:
          uiType: text
          path: spec.components.engine.config
          fieldParams:
            label: "Engine configuration"
            placeholder: |2
              operationProfiling:
                mode: slowOps
                slowOpThresholdMs: 200
            multiline: true
            minRows: 3
            maxRows: 8
      componentsOrder:
        - storageClass
        - configuration
  sectionsOrder:
    - databaseVersion
    - resources
    - advanced
```

---

## Declare monitoring support

Users send an Instance's monitoring data somewhere by listing `MonitoringDestination`s in
`spec.monitoring.destinations[]`. A destination is one backend server (a PMM server, a
Prometheus) and references the `MonitoringClass` that the backend's extension installs. Core
creates one `MonitoringBinding` per entry, and the binding is rendered in one of two execution
modes:

- **ProviderManaged**: your provider renders the engine operator's native integration (for
  example `spec.pmm` on a Percona operator CR) in `Sync`.
- **ExtensionManaged**: the class's extension wires the backend (a `PodMonitor`, a
  `VMPodScrape`) from the endpoints and credentials your provider publishes on the Instance.

When a class fits your provider in both modes, core picks ProviderManaged and records the
mode on the binding once. In both modes the extension still claims the class
(every class whose `spec.controllerName` is its `--controller-name`) and checks the class's
destinations.

`definition/monitoring.yaml` declares which of these your provider supports.
`provider-sdk generate` publishes it as `spec.monitoring` on the `Provider`, where core reads it
to decide which classes can serve your Instances. The file is optional: without it, or while
every line is commented out, the provider declares no monitoring support. `provider-sdk init`
writes a commented-out example.

The file has two blocks.

**`integrations`** lists the operator-native integrations your provider renders itself, keyed
by integration name, a DNS label such as `pmm`. A `MonitoringClass` whose
`providerManaged.integration` has that name is ProviderManaged for your Instances when its
agent version is in `agentVersions`: a semver range of full versions, where space-separated
comparators must all hold (`>=3.0.0 <4.0.0`) and `||` separates alternatives
(`>=2.41.0 <3.0.0 || >=3.1.0 <4.0.0`). Omitting `agentVersions` accepts any agent version.
`authModes` lists the class's authentication modes your provider renders (`ServiceAccountToken`
for PMM); a destination using any other mode is not bound to your Instances. It is required:
list only modes whose credentials you actually hand to the agent.

`contractModule` names the Go module of the integration's contract, such as
`github.com/openeverest/monitoring-pmm/api` for `pmm`: the Go types of the parameters of the
integration's destinations and of an Instance's entries for them, with strict decoders. Your
provider imports it to decode those parameters, so your `go.mod` requires it. With
`contractModule` set, `provider-sdk generate` publishes the contract's two parameter schemas as
the integration's `destinationParametersSchema` and `instanceParametersSchema`, in the version
your `go.mod` selects and closed at the root (`additionalProperties: false`). Core checks the
parameters against them as well as against the class, so a parameter newer than the contract
your provider was built with is reported before it reaches your `Sync`. Without
`contractModule` no schema is published and core checks the parameters against the class
only. The schemas cannot be written in `monitoring.yaml`.

A contract module holds the two schemas at its root as `zz_generated.destination-parameters.yaml`
and `zz_generated.instance-parameters.yaml`: OpenAPI v3 schemas of objects, generated from its
Go types. `generate` reads them from the module's directory as `go list -m` resolves it from your
module, so a `replace` directive or a `go.work` that points at a local checkout of the contract
is honoured, and downloads the module into the module cache when it is not there yet.

**`componentTypes`** declares what each component type exposes to ExtensionManaged classes,
keyed by the component *type* from `provider.yaml` (`pxc`, `mongod`), not by component name:

| Field | Meaning |
|---|---|
| `metrics` | `Native` when the process serves OpenMetrics itself, `Exporter` when your provider can run an exporter for it on demand, `None` otherwise. Defaults to `None`. |
| `connection` | `Supported` when monitoring agents can connect to the component over its native protocol with the `monitor` credential (see [Connections and pod metadata](#implement-it)), `None` otherwise. Defaults to `None`. |
| `podMetadata` | `Supported` when your provider renders the pod annotations monitoring classes request (`c.MonitoringPodAnnotations`, see [Connections and pod metadata](#implement-it)) into the pods of the type, `None` otherwise. It is per type because whether annotations reach the pods depends on each component's operator CRD. Defaults to `None`. |

**The kind of a component type** lives in `definition/provider.yaml`, next to the component
mapping, not in `monitoring.yaml`: it classifies the software (`mysql`, `mongodb`,
`postgresql`, `haproxy`) for monitoring classes, the UI and future backup classes alike, and
`provider-sdk generate` publishes it as `Provider.spec.componentTypes.<type>.kind`. Databases
use OpenTelemetry `db.system.name` values; other values are allowed and match no class that
filters on kinds it does not list. It must match the `Provider` CRD pattern, which
`make generate` prints when it does not. It is optional per type, but every type listed under
`componentTypes` in `monitoring.yaml` needs one: the runtime sets the `kind` of every published
endpoint from it and publishes no endpoint of a type without one.

```yaml
# definition/provider.yaml
components:
  engine:
    type: pxc
  proxy:
    type: haproxy
componentTypes:
  pxc:
    kind: mysql
  haproxy:
    kind: haproxy
```

A provider whose operator has a native PMM integration, which can run an exporter sidecar for
the database and whose proxy serves its own metrics (Percona XtraDB Cluster):

```yaml
# definition/monitoring.yaml
integrations:
  pmm:
    agentVersions: ">=3.0.0 <4.0.0"
    authModes: [ServiceAccountToken]
    contractModule: github.com/openeverest/monitoring-pmm/api
componentTypes:
  pxc:
    metrics: Exporter
  haproxy:
    metrics: Native
```

A provider that renders no integration and whose engine serves metrics itself:

```yaml
# definition/monitoring.yaml
componentTypes:
  clickhouse:
    metrics: Native
```

with `clickhouse: {kind: clickhouse}` under `componentTypes` in `provider.yaml`.

`make generate` fails, naming the field, when an integration name is not a DNS label, when
`agentVersions` is not a valid range, when an integration lists no `authModes` or a mode that
is not PascalCase, when `contractModule` is not a module your `go.mod` requires or lacks either
schema file (or holds anything but an object schema in it), when `monitoring.yaml` writes the
parameter schemas itself, when a `componentTypes` key (in either file) is not the type of a component
in `provider.yaml`, when a type listed in `monitoring.yaml` has no `kind` in `provider.yaml`,
when `monitoring.yaml` still declares a `kind` (it says where to move it), or when `kind`,
`metrics`, `connection` or `podMetadata` holds a value the `Provider` CRD would reject.

### Implement it

Core treats your provider as compatible with every class the declaration fits, so implement
each capability you declare with provider-runtime's two optional interfaces. Once your provider
implements either, the runtime watches the Instance's bindings and the destinations and classes
they reference, writes `Instance.status.monitoring` and the `MonitoringConfigured` condition
after every `Sync`, and writes the `Configured` condition of ProviderManaged bindings. Grant it
that access in `internal/provider/rbac.go`, then run `make generate`:

```go
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses;monitoringdestinations;monitoringbindings,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringbindings/status,verbs=patch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get
```

The `namespaces` rule reads the UID of `kube-system`, which identifies the cluster to the
backends.

**Integrations** (`controller.MonitoringIntegrationsProvider`). `MonitoringIntegrations()`
returns the names under `integrations`; a binding for any other integration is reported
`RenderFailed`. Render the integration inside `Sync`, in the same `c.Apply` as the rest of the
engine CR (a second apply of that CR would prune what the first one set), from
`c.MonitoringBindings()`. The ProviderManaged binding whose `Apply` is true resolves everything
the integration needs: the server address from the destination's parameters
(`Destination.Spec.Parameters`, e.g. `url` for the `pmm` class; decode it with the contract's
strict decoder, such as `pmm.DecodeDestination`, and report an error as the binding's
`RenderFailed`, so a parameter your build does not know is never ignored), the credentials from
`c.MonitoringCredentials(binding)` (the destination's authentication mode and its credentials
Secret data, already checked against the keys the class requires for that mode), the agent
image from `Class.Spec.ProviderManaged.AgentImage` and per-Instance settings from
`Binding.Spec.Parameters`. Honour `Destination.Spec.TLS` if your agent can; if it cannot
verify the server certificate at all, stage
`c.SetMonitoringBindingResult(bindingName, monitoringv1.ReasonAgentTLSNotVerified, message)`
so users see that the connection is not verified, whatever `spec.tls` says.
`c.RequiredSources()` turns the bindings into one `Requirement` per integration, so the gate is
one line, `req.Integrations["pmm"].Else(livePMMEnabled)`: `Required` renders from the `Apply`
binding, `NotRequired` removes the integration, and `Unresolved` (a destination or class is
missing or not accepted yet, often only during an upgrade) keeps every live integration exactly
as the engine CR carries it.

A binding you cannot render, such as one with a missing token or an invalid parameter, is
staged with
`c.SetMonitoringBindingResult(bindingName, monitoringv1.ReasonRenderFailed, message)`
and left out of the CR. Never return it as a `Sync` error, which would fail the whole Instance
over one destination. The runtime reports the staged result on the binding, and `Configured` on
the others once `Sync` succeeds.

**Sources** (`controller.MonitoringSourcesProvider`). `MonitoringSources(c)` returns the
`oecorev1.MonitoringSources` that ExtensionManaged classes scrape, one `metrics` entry per
component that serves an endpoint:

- `Exporter` means your provider *can* run an exporter on demand, not that it always does. Run
  it only while a bound class needs metrics: `req.Metrics.Else(hasExporter(live))`. `Required`
  starts it, `NotRequired` stops it, and `Unresolved` keeps what is live, so pods do not restart
  while a class is reinstalled. A PMM-only Instance runs no exporter.
- Publish only endpoints that are serving: nothing before the engine CR is Ready, and an
  exporter's endpoint only while it runs.
- `podSelector` must contain `controller.InstanceLabel` set to the Instance name.
- An endpoint that needs authentication names a profile in `auth.credentialProfile`, listed in
  `credentials`. Credential Secrets live in the Instance's namespace, are controlled by the
  Instance (`c.Apply` sets that) and hold the keys `username` and `password`
  (`oecorev1.CredentialSecretKeyUsername` and `CredentialSecretKeyPassword`).

The runtime validates the result before publishing it. It drops endpoints of component types
`componentTypes` does not declare, selectors without the Instance label, and credentials the
Instance does not control along with the endpoints that use them, and it stamps the identity
labels itself. An error keeps the previous sources and shows in `MonitoringConfigured`.

Both gates in one `Sync`, with `live` the engine CR as the cluster holds it:

```go
req, err := c.RequiredSources()
if err != nil {
    return err
}
cluster := buildCluster(c)
if req.Integrations["pmm"].Else(pmmEnabled(live)) {
    // From the Apply binding, else copied from live; stages RenderFailed on bad input.
    cluster.Spec.PMM = renderPMM(c, live)
}
if req.Metrics.Else(hasExporter(live)) {
    cluster.Spec.Sidecars = append(cluster.Spec.Sidecars, exporterSidecar(c))
}
return c.Apply(cluster)
```

**Connections and pod metadata.** Some backends (Coroot, Datadog) do not scrape an HTTP
endpoint: their agent connects to the database over its native protocol and finds it through
annotations on the database pods. Declare `connection: Supported` on the component types that
accept such connections, and `podMetadata: Supported` on those whose pods get the requested
annotations, then:

- Publish one `connections` entry per serving component, reached on each pod directly: `podSelector`
  with `controller.InstanceLabel`, `container`, `port`, and `auth.credentialProfile: monitor`.
- Publish the `monitor` credential (`oecorev1.CredentialProfileMonitor`): an Instance-owned
  Secret with `username`/`password` of a read-only monitoring user (MongoDB `clusterMonitor`
  plus `read` on `local`, PostgreSQL `pg_monitor`). Never point at your operator's system-users
  Secret, which holds admin credentials. Create it while `req.Connections` is `Required`.
- Set `tls` whenever the endpoint *accepts* TLS, not only when it requires it (`required: true`
  then), with the CA and, if the server asks for one, a client certificate Secret. Agents are
  then configured the same way before and after TLS is tightened, so tightening it does not
  roll the pods a second time.
- On every `Sync`, merge `c.MonitoringPodAnnotations(component)` into the pod template
  annotations of each component, in the same `c.Apply` as the rest of the engine CR. The
  runtime returns only keys under the prefixes the bound class declares, holds them while a
  binding is pending and drops them once it is removed or rejected. Every change rolls the
  pods, which core reports as `RollingRestart` on the class.

```yaml
# definition/monitoring.yaml
componentTypes:
  mongod:
    metrics: Exporter
    connection: Supported
    podMetadata: Supported
```

---

## Support stopping instances

Users stop an Instance's compute, keeping its volumes and data, with
`spec.lifecycle.runPolicy: Stopped`, and start it with `Running`.
Your provider does this through the operator's own mechanism, such as
`spec.pause` on Percona operators or the hibernation annotation on
CloudNativePG.

Declare the support in `definition/provider.yaml`. `provider-sdk generate`
publishes it as `spec.lifecycle.stop` on the `Provider`. Without it, the
runtime rejects Instances that ask to be stopped.

```yaml
# definition/provider.yaml
name: my-database
lifecycle:
  stop: {}
components:
  engine:
    type: mongod
```

Then implement it:

- **Sync** renders the operator's pause or hibernation switch from
  `c.Instance().StopRequested()`. Keep rendering everything else as usual.
  Deleting a stopped Instance needs nothing special: delete the operator CR
  in `Cleanup`, as for a running Instance.
- **Status** returns `controller.Stopped()` once the operator reports that the
  engine is stopped. You don't have to report the transitions. While a stop is
  requested, the runtime uses `Stopping` for ordinary progress. After a start,
  it uses `Starting` until you report `Ready`.

The runtime enforces the rest:

- It rejects any other spec change, except `deletionPolicy`, while the
  Instance is stopped, and in the update that stops or starts it.
- It disables backup schedules in the Instance your `Sync` receives, so the
  operator takes no scheduled backups. Storages and PITR settings are passed
  unchanged.
- It holds every maintenance action above `NonDisruptive`, even if approved,
  with the `MaintenancePending` reason `Stopped`.
- It holds Backups and Restores that have not started as `Pending`, without
  calling `SyncBackup` or `SyncRestore`, until the Instance starts. Backups of
  a schedule are still synced, so you adopt the operator backup they mirror.

---

## Implement the provider interface

The core of your provider is in `internal/provider/`. You must implement four
methods:

### Validate

Checks the rules about the Instance alone and returns every error with its
field path. It gets the Instance and the `Provider`, and no client:

```go
func (p *Provider) Validate(in controller.ValidationInput) controller.ValidationResult {
    if in.Instance.GetTopologyType() != "sharded" {
        return controller.ValidationResult{}
    }
    components := field.NewPath("spec", "components")
    engine := in.Instance.Spec.Components["engine"]
    cfg := in.Instance.Spec.Components["configServer"]
    if engine.Replicas != nil && cfg.Replicas != nil && *engine.Replicas > 1 && *cfg.Replicas < 3 {
        return controller.ValidationResult{Errors: field.ErrorList{field.Invalid(
            components.Key("configServer").Child("replicas"), *cfg.Replicas,
            "must be at least 3 when spec.components[engine].replicas is greater than 1",
        )}}
    }
    return controller.ValidationResult{}
}
```

Where a rule goes:

| Rule | Where |
|---|---|
| Anything the `Provider` CR declares: topology, components, versions, parameter types, unknown fields, `supportedFields` and any declared bound | Nothing to write: the runtime checks it before `Validate`, so `Validate` can rely on it |
| A single-field bound or enum | A [schema marker](#schema-markers) on the parameters type, or a keyword in `supportedFields` |
| Any other rule about the Instance, including rules across components and topologies | `Validate` |
| A rule about another object's contents, such as the keys of the user Secret | The optional `ValidateReferences(c *controller.Context) (field.ErrorList, error)`, which runs after `Validate` and before `Sync` |

Errors from the runtime's checks or from `Validate` set `Ready=False` with
reason `ValidationFailed` and `Stalled=True`, keep the phase, skip `Sync`, and
are checked again when the Instance or the `Provider` changes. Warnings are
recorded as a Warning Event.

`ValidateReferences` runs only once the objects the Instance names exist, so
it checks their contents, not their existence. Give each error the path of the
Instance field that names the object, for example `spec.userSecretRef.name`:
errors set `Ready=False` with reason `InvalidReference`, skip `Sync`, and are
checked again every minute, since the other object can change without an event
on the Instance. Return an `error` only for a check that could not run, such as
a failed read; it is retried with backoff and leaves the status as it is.

#### Admission

The scaffold also serves these checks and `Validate` as an admission webhook,
so `kubectl apply`, Argo CD, Flux, the API and the UI get every error, with its
field path, before the Instance is stored, `--dry-run=server` included.
`main.go` turns it on with `reconciler.WithAdmission()`, and the chart's
`templates/admission.yaml` registers it:

- Only your provider's Instances reach it, on create and when the spec changes.
- `failurePolicy: Ignore` with a 3-second timeout: while your provider is down,
  rolling out or unreachable, writes are admitted, and the reconciler reports
  `ValidationFailed` once it is back. A bug in your webhook can never block an
  Instance write, including the one that fixes it.
- On an update, `Validate` gets the stored Instance as `in.Old`, so it can
  enforce rules about transitions; an error the stored Instance already had
  does not block the update, so an Instance written under an older release of
  your provider stays editable.
- If your provider handles backups, the webhook also rejects a backup class
  that exists but doesn't fit the Instance: one that isn't ProviderManaged,
  doesn't list your provider, or whose limits or PITR schema the Instance's
  backup configuration breaks.
- Objects the Instance names never block a write, since they may be created
  after it. A missing Provider, backup class, backup storage or user Secret,
  and the errors `ValidateReferences` returns for the ones that exist, come
  back as warnings, which `kubectl` prints.

The template fixes the registration's shape: it has no values for
`failurePolicy`, the timeout, `rules` or `matchConditions`. The serving
certificate is generated by the chart and kept across upgrades, or taken from
`admission.certs`, or issued by cert-manager with
`admission.certManager.enabled=true`. Tools that render the chart without
reaching the cluster, such as Argo CD, generate a new certificate on every
sync; the webhook then admits every write until the new certificate reaches
the pod, typically within a minute, so prefer cert-manager there.

The webhook needs the certificate the chart mounts, so `make run`, which runs
the provider on your machine, passes `--admission=false`.

Test `Validate` the way the runtime runs it, with `validationtest` and the
`provider-spec.yaml` your chart ships:

```go
func TestValidate(t *testing.T) {
    v := validationtest.New(t, New(), "../../charts/my-provider/generated/provider-spec.yaml")
    res := v.Run(validationtest.Load(t, "testdata/validate/sharded-one-config-server.yaml"), nil)
    require.Len(t, res.Errors, 1)
    assert.Equal(t, "spec.components[configServer].replicas", res.Errors[0].Field)
}
```

#### Realize it or reject it

Every field in `InstanceSpec` must be either realized or rejected. A field
the provider silently drops is worse than one it does not support: the API
accepts the object, the user believes the setting took effect, and nothing
tells them otherwise. `service.type: LoadBalancer` quietly downgraded to
ClusterIP and `schedulingPolicy.tolerations` quietly ignored are the same bug,
and both are usually discovered during the outage they were meant to prevent.

There are two ways to enforce this, and choosing between them is part of
designing a field:

- **Declarative** — publish a catalog and let the runtime validate against it:
  `topology.type` against `spec.topologies`, `version` against the version
  bundles, `parameters` against `parametersSchema`. Unsupported means
  undeclared, so rejection is automatic and cannot be forgotten. Prefer this
  wherever it fits.
- **Imperative** — for fields with no catalog, reject in `Validate()` with an
  error on the field that names the provider, so the user knows where the
  limitation comes from:

  ```go
  if engine.SchedulingPolicy != nil && len(engine.SchedulingPolicy.Tolerations) > 0 {
      errs = append(errs, field.Forbidden(
          field.NewPath("spec", "components").Key("engine").Child("schedulingPolicy", "tolerations"),
          fmt.Sprintf("provider %q does not support tolerations", in.Provider.Name),
      ))
  }
  ```

Fields realized by the runtime rather than the provider — `deletionPolicy`,
the backup cascade — are out of scope for provider validation.

### Sync

Create or update operator resources. This is called on every
reconciliation.

```go
func (p *Provider) Sync(c *controller.Context) error {
    // Build the operator CR from the Instance spec
    operator := &operatorv1.MyDatabase{
        ObjectMeta: c.ObjectMeta(c.Name()),  // Sets ownership
        Spec:       buildOperatorSpec(c),
    }
    // Lets the runtime find the component's pods (see Status)
    operator.Spec.PodLabels = c.PodLabels("engine")

    // Apply creates or updates the resource
    if err := c.Apply(operator); err != nil {
        return err
    }

    return nil
}
```

`c.ObjectMeta(name)` labels the object with the Instance's name under
`core.openeverest.io/instance` (`controller.InstanceLabel`). Select the
objects you created for an Instance by that label.

**Don't set `app.kubernetes.io/instance` on objects you create**, nor in the
pod templates and selectors of workloads you create. Helm sets that label to
the release name, and Argo CD tracks which objects belong to an Application by
it by default: an object created at runtime that carries it with a database's
name looks, to Argo CD, like part of an Application named after the database,
and Argo CD can show it as out of sync or prune it. Use
`controller.InstanceLabel` or a key under your own
`<name>.providers.openeverest.io/` prefix instead. Reading the label from pods
an operator creates, and selecting on it there, is fine: the operator owns
those labels.

#### Objects the Instance must not own

`c.Apply` makes the Instance the controller owner of what it applies, so the
garbage collector deletes the object with the Instance. A foreground deletion
of the Instance deletes what it owns at once, before `Cleanup` runs. When that
would take data with it, for example an engine cluster whose volumes are to be
kept, apply the object without an owner:

```go
if retainVolumes {
    err = c.Apply(cluster, controller.WithoutOwner())
} else {
    err = c.Apply(cluster)
}
```

`controller.WithoutOwner()` adds no owner reference. It marks the object with
the Instance's UID in the `core.openeverest.io/instance-uid` annotation
(`controller.InstanceUIDAnnotation`) instead, and writes an existing object
only if the Instance controls it, or if it has no controller and carries this
Instance's UID there. Like `c.Apply`, it never takes over an object created
outside the Instance, nor one left behind by an earlier Instance of the same
name, and returns a `*controller.ResourceNotControlledError` for one.

The two write the same object in turn, so the choice can follow the spec:
`WithoutOwner` removes every owner reference to the Instance the object has, and
a later `c.Apply` without it makes the Instance the controller owner again and
removes the annotation. Don't remove the owner reference yourself first: an
object with neither the reference nor the annotation is refused. The object is
not deleted with the Instance, so delete or keep it in `Cleanup`. `WatchOwned`
doesn't see an object without an owner reference: map events of its kind to the
Instance with `WatchExternal`, by `controller.InstanceLabel` or by name. See
[Applying objects](../provider-runtime/controller/README.md#applying-objects)
for the details.

### Status

Read what the engine looks like and report it as facts: whether it runs what
the Instance asks for, whether clients can connect, what is wrong, which long
operation is running. The runtime turns these facts into the Instance's
phase, conditions and status word, the same way for every provider, so a
provider chooses no phase, no words and no severities.

The runtime writes `Instance.status` for you, with server-side apply under the field manager `openeverest-provider/<provider name>`: it applies only the fields it owns, so a status field another writer, such as core, applies on the Instance survives your reconciles, even those of an older provider build whose types do not know it. Never write `Instance.status` yourself.

```go
import oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"

func (p *Provider) Status(c *controller.Context) (controller.Status, error) {
    db := &operatorv1.MyDatabase{}
    if err := c.Get(db, c.Name()); err != nil {
        if apierrors.IsNotFound(err) {
            // Sync has run; the cache has not caught up yet.
            return controller.Progressing("Waiting for the MyDatabase to be created"), nil
        }
        return controller.Status{}, err
    }

    status := controller.Progressing(waitingFor(db))
    if db.Status.ObservedGeneration == db.Generation && db.Status.State == "ready" {
        status = controller.Ready()
    }

    if db.Status.ReadyMembers > 0 {
        status = status.WithAvailable(controller.Available)
        status.ConnectionDetails = connectionDetails(db)
    } else {
        status = status.WithUnavailable("NoMemberReady", "No member of the cluster is ready")
    }

    if db.Status.Version != "" && db.Status.Version != db.Spec.Version {
        status = status.WithOperation(oecorev1.ConditionUpgrading, "RollingOutVersion",
            "Upgrading to "+db.Spec.Version)
    }
    if db.Status.State == "error" {
        status = status.WithProblem(problemReason(db.Status.Message), db.Status.Message)
    }

    return status.WithDesiredReplicas("engine", engineReplicas(c.Instance())), nil
}
```

For real ones, read the `Status` of the Percona providers, each with a
"Status" section in its README that says where every fact comes from:

- [provider-percona-server-mongodb](https://github.com/openeverest/provider-percona-server-mongodb/blob/main/internal/provider/status.go):
  availability from the member states the operator records, rollouts from the
  StatefulSets, and an uncached read of the operator object.
- [provider-percona-xtradb-cluster](https://github.com/openeverest/provider-percona-xtradb-cluster/blob/main/internal/provider/status.go):
  availability from the operator's ready counts, `Unknown` when it cannot
  count, operator-native restores, and `StorageResizing` from the operator's
  resize mark.
- [provider-percona-postgresql](https://github.com/openeverest/provider-percona-postgresql/blob/main/internal/provider/status.go):
  availability from the endpoints of the Patroni leader Service, a resize
  confirmed against the PVCs, and a cluster paused outside OpenEverest.

#### What the Instance shows

The runtime derives all of these; your provider writes none of them.

- **`status.phase`** says where the Instance is in its life, and nothing else:
  `Pending` until the database has first been available, `Provisioned` from
  then on, `Terminating` once deletion is requested. It only moves forward
  and says nothing about health now, so don't decide anything on it.
- **Summary conditions** answer the questions every reader has:

  | Condition | Answers |
  |---|---|
  | `Available` | Can clients connect right now? |
  | `Ready` | Has the Instance converged? Its reason is the status word every client shows (kubectl, everestctl, Argo CD, the UI), and its message one sentence a person can act on. |
  | `Reconciling` | Wait: the runtime or the provider is working towards the spec. |
  | `Stalled` | Act: the Instance will not converge without a person. |
  | `NeedsAttention` | A problem is observed, even one that may still clear. |

  While `Ready` is not `True`, exactly one of `Reconciling` and `Stalled` is.
- **Checks** gate `Ready`. `True` is fine, `Unknown` is in progress and
  `False` is a problem: `ReferencesResolved`, `Synced`, `PodsScheduled`,
  `PodsReady`, `EngineHealthy`, `DataSourceReady` and `BackupConfigured`.
- **Operations**, `Restoring`, `Upgrading` and `StorageResizing`, are `True`
  while one runs and `False` with reason `Succeeded` once it has ended.

The status word is `Creating` until the database has first been available and
`ApplyingChanges` afterwards, unless something more specific applies: the
type of the operation that is running, or the reason of a problem, whether a
failing check or one you report. What is merely in progress, such as pods
that are starting, keeps the Instance from being `Ready` and leaves the word
alone.

#### What you report

`controller.Status` holds the facts. Start from a constructor and add to it
with the `With...` methods, which take and return a `Status` by value: always
use the result.

| Fact | Set it with | What the Instance shows |
|---|---|---|
| Converged | `Ready()`, `ReadyWithConnectionDetails(d)`; `Progressing(message)` while not | `Ready=True` once every check passes |
| Message | `Progressing(message)` | `Ready`'s message while it waits |
| Available | `WithAvailable(a)`, `WithUnavailable(reason, message)` | `Available`; the first `True` makes the phase `Provisioned` |
| Problem | `WithProblem(reason, message)` | `EngineHealthy=False` and `NeedsAttention=True` at once, with the reason as the status word; `Stalled=True` if it lasts 10 minutes |
| Terminal problem | `WithTerminalProblem(reason, message)` | `Stalled=True` at once |
| Operation | `WithOperation(conditionType, reason, message)` | The operation's condition is `True`, its type is the status word, and it has no deadline |
| Connection details | `ReadyWithConnectionDetails(d)`, or the `ConnectionDetails` field | The Secret named by `status.connectionSecretRef`, and `ConnectionDetailsReady` |
| Desired replicas | `WithDesiredReplicas(component, n)` | `status.components[].desiredReplicas`, which clients show the ready pods against |

Report only what the operator tells you. When it cannot tell, say `Unknown`
or leave the fact to the runtime, and write the limit down in your README.

**Converged.** The operator has acted on the latest generation of its object
and reports it ready, and the workloads it runs have rolled out. Compare the
operator's `status.observedGeneration`, or a condition's
`observedGeneration`, with the object's `metadata.generation`: right after
`Sync` applies a change, the operator still reports the previous
configuration as ready. Where the operator publishes neither, use the
strongest signal it has, typically a ready condition plus the rollout of its
workloads: a StatefulSet whose `currentRevision` equals its `updateRevision`
with every replica updated and ready, or a Deployment whose
`observedGeneration` is current with every replica updated and available.
Watch those workloads too, with `controller.WatchExternal` and a handler that
maps them to their Instance, so a finished rollout reconciles it; and grant
`list` and `watch` on them.

The cache can also lag behind `Sync`. When a stale read could let an old
"ready" through, read the operator object past it: the client does not cache
unstructured objects, so get it as an `unstructured.Unstructured` and decode
it (see `uncachedCluster` in provider-percona-server-mongodb).

**Message.** While not converged, say what is being waited for, in the
operator's words where it has any. A wait that names no operation is reported
as `Stalled`, with reason `ProgressDeadlineExceeded`, after 30 minutes.

**Available.** Whether clients can use the published endpoint right now,
judged from the operator's signals: ready replicas of the serving tier, a
primary or leader, a ready endpoint. Never from pods merely existing. A
highly available cluster stays available through a rolling change. Report
`Unavailable` while an in-place restore runs and while the engine is paused
or stopped, and `AvailabilityUnknown` when the operator cannot tell; give
both a reason and a message, such as `NoPrimary`, "Replica set rs1 has no
primary". Leave it unset only when the operator says nothing at all: the
runtime then assumes `True` once converged, `False` until the database has
first been available, and `Unknown` otherwise.

**Problems.** `WithProblem` reports something wrong with the engine that may
still clear by itself: an operator error, a failed condition. Pick a
CamelCase reason from what the operator gives you, a condition reason or a
recognisable fragment of its message, and `EngineError` otherwise. The reason
becomes the status word, so give each cause its own. Waits are not problems:
a write conflict ("the object has been modified") or an operator retrying
with back-off belongs in the message of a status that is not converged. The
reasons `Converged`, `Reconciling`, `Stalled` and `NoProblems` are reserved;
a problem that uses one, or a malformed reason, is reported as `EngineError`.

**Terminal problems.** `WithTerminalProblem` only when nothing the provider
does can fix it. The typical case is an operator object paused or stopped by
a field `Sync` never sets: report `PausedOutsideOpenEverest`, with
`Unavailable`. An operator error is rarely terminal: unless the operator
says which generation it is about, the error showing right after a fix may
be the one being fixed.

**Operations.** `WithOperation` names a long operation by the condition that
reports it:

| Condition type | Report it while |
|---|---|
| `oecorev1.ConditionRestoring` | a `Restore` of this Instance runs. `Restoring(message)` is the shorthand. |
| `oecorev1.ConditionUpgrading` | a new engine version rolls out |
| `oecorev1.ConditionStorageResizing` | volumes are being expanded |

A named operation has no deadline, so name everything that can take long. An
operation that carries out what someone asked for, such as a version change
in the spec or a `Restore`, keeps the Instance from being `Ready`; one the
engine started on its own on a converged spec leaves it `Ready` and only
supplies the status word. Report an operation only when the operator lets you
tell it reliably, and leave it out otherwise.

**Connection details.** Report them as soon as clients can connect, not only
once converged: whoever is told the database is available must find where to
connect, and the details must follow a change that is still rolling out.
`ReadyWithConnectionDetails` sets them on a converged status; on any other,
set the `ConnectionDetails` field. Fill in the well-known fields (`Type`,
`Host`, `Port`, `Username`, `Password`, `URI`) so the API server can serve
them without knowing your engine; `AdditionalProperties` carries the rest.

**Desired replicas.** Call `WithDesiredReplicas` for each component in
`definition/provider.yaml` that has pods of its own: the number it will have
once the current spec has converged, with your defaults, summed over the
groups it spans, such as the replica sets of every shard. Compute it from the
Instance with the same helpers `Sync` uses, not from the operator object,
which may still describe the previous spec. Leave out sidecars.

**Testing.** Keep the translation a pure function of what you read, such as
`observe(db, statefulSets) controller.Status`, and cover each state you
report with a table-driven test: converged or not, available or not, each
problem reason and whether it is terminal, each operation, and the desired
replicas.

#### What the runtime does for you

Don't report these again:

- **Seeding.** While a new Instance is seeded from `spec.dataSource`, the
  runtime reports `DataSourceReady=Unknown`, the `Restoring` operation with
  reason `Seeding`, and `Available=False` with reason `LoadingData`, whatever
  you report. A `Status` that calls `c.GetDataSourceStatus()` only to report
  a restore can drop that branch.
- **Pods.** The runtime counts the pods that carry the labels
  `c.PodLabels(component)` returns into `status.components`. It reports a pod
  that has waited more than a minute for a node (`PodsScheduled=False`,
  `Unschedulable`) and one in a back-off (`PodsReady=False`,
  `CrashLoopBackOff`, `ImagePullBackOff`, `CreateContainerConfigError`). Call
  `PodLabels` in `Sync` for every component, put the labels on its pods,
  usually through the operator's pod labels field, and grant `list` and
  `watch` on pods. Without them the runtime reports nothing about pods.
- **Errors.** When a read or a write fails, return the error from `Sync` or
  `Status`; don't turn it into a problem. It is retried with backoff and, on
  an Instance that had converged, changes nothing at first. Once the calls
  have failed for a minute without a success, the runtime reports
  `Synced=False` with reason `ReconcileError`. To be called again later
  without an error, return `controller.WaitFor(reason)` from `Sync` or
  `Cleanup`; the Instance reads as in progress with the reason as its message.
- **Validation, references and deletion.** A rejected spec
  (`ValidationFailed`), a missing or rejected object the Instance names
  (`ReferencesResolved=False`) and a deletion in progress are the runtime's.
- **Deadlines.** A problem that lasts 10 minutes, and a wait that names no
  operation and lasts 30, are reported as `Stalled`. Change them with
  `reconciler.WithProblemDeadline` and `reconciler.WithProgressDeadline`.
  Their clocks are kept in memory: they start again when the provider
  restarts, and they assume one replica of it is running.

#### Migrating from the phase helpers

`Status` used to choose a phase. The CRD now accepts only `Pending`,
`Provisioned` and `Terminating`, so `Provisioning`, `Initializing`, `Ready`,
`Updating`, `Failed`, `Restoring`, `Suspending`, `Suspended` and `Resuming`
are gone, and so is `status.message`: read the `Ready` condition's message
instead. The helpers that named a phase still compile but are deprecated:
each now means "not converged yet" and drops whatever the phase said, so an
`Updating` that was a volume resize no longer tells anyone a resize is
running. Replace every call:

| Before | After |
|---|---|
| `Pending(msg)`, `Provisioning(msg)`, `Initializing(msg)` | `Progressing(msg)`, with `WithUnavailable(reason, msg)` when the operator says nothing serves yet |
| `Updating(msg)` for a rolling change | `Progressing(msg)`, with `WithAvailable(controller.Available)` when the operator says clients can still connect |
| `Updating(msg)` for a version upgrade | `Progressing(msg).WithOperation(oecorev1.ConditionUpgrading, "RollingOutImage", msg)` |
| `Updating(msg)` for a PVC resize | `Progressing(msg).WithOperation(oecorev1.ConditionStorageResizing, "ResizingVolumes", msg)` |
| `Updating(msg)` or `Restoring(msg)` during a restore | `Restoring(msg).WithUnavailable("Restoring", msg)` while a `Restore` of the Instance runs; nothing while it is seeded from `spec.dataSource` |
| `Suspending(msg)`, `Resuming(msg)` | `Progressing(msg)` |
| `Suspended()` | `WithUnavailable("Paused", …)`, plus `WithTerminalProblem("PausedOutsideOpenEverest", …)` when it was stopped outside OpenEverest |
| `Failed(msg)` | `WithProblem(reason, msg)` with a reason that names the cause, `WithTerminalProblem` only when nothing but a person can fix it, or a returned error when the call itself failed |
| `ReadyWithConnectionDetails(d)` only once ready | The same, and the `ConnectionDetails` field as soon as clients can connect |

Then:

- Add `WithAvailable` or `WithUnavailable` wherever the operator tells you,
  and `WithDesiredReplicas` for every component with pods.
- Label the pods with `c.PodLabels` in `Sync`, and grant `list` and `watch`
  on pods.
- In chainsaw tests, assert `phase: Provisioned` with
  `(conditions[?type == 'Ready'].status | [0]): "True"` instead of
  `phase: Ready`, wait on conditions instead of removed phases, also in
  scripts (`kubectl wait --for=condition=Ready`), and drop `status.message`
  assertions.
- `golangci-lint` flags any remaining deprecated helper (`staticcheck`
  SA1019).

### Cleanup

Handle deletion. Delete operator resources when the Instance is deleted.

```go
func (p *Provider) Cleanup(c *controller.Context) error {
    operator := &operatorv1.MyDatabase{
        ObjectMeta: c.ObjectMeta(c.Name()),
    }
    return c.Delete(operator)
}
```

### Provider Setup

Configure your provider with schemes and watch configs:

```go
func New() *Provider {
    return &Provider{
        BaseProvider: controller.BaseProvider{
            ProviderName: common.ProviderName,
            SchemeFuncs: []func(*runtime.Scheme) error{
                operatorv1.SchemeBuilder.AddToScheme,  // Register operator types
            },
            WatchConfigs: []controller.WatchConfig{
                controller.WatchOwned(&operatorv1.MyDatabase{}),  // Watch operator CRs
            },
        },
    }
}
```

### Adding Watches

When you add a new resource to `WatchConfigs`, add the corresponding RBAC markers:

```go
// In provider.go
WatchConfigs: []controller.WatchConfig{
    controller.WatchOwned(&operatorv1.MyDatabase{}),
    controller.WatchOwned(&operatorv1.MyBackup{}),  // new watch
},

// In rbac.go (or provider.go)
// +kubebuilder:rbac:groups=mydb.example.com,resources=mybackups,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=mydb.example.com,resources=mybackups/status,verbs=get
```

Then run `make generate` to update the RBAC manifests.

### Helper Patterns

**Getting component specs:**

```go
engine := c.Instance().Spec.Components["engine"]
// engine.Replicas, engine.Resources, engine.Storage, engine.Version, engine.Image
```

**Getting default images from the Provider spec:**

```go
spec, err := c.ProviderSpec()
if err != nil {
    return err
}
image := controller.GetDefaultImageForComponent(spec, "engine")
```

**Decoding topology parameters:**

```go
var params sharded.ShardedTopologyParameters
if c.TryDecodeTopologyParameters(&params) {
    // Use params.NumShards, etc.
}
```

## Add backup and restore support

Backup support is entirely optional. If your operator doesn't support backups,
skip this section. Backup integration requires two parts:

1. **BackupClass definitions** (describing available backup/restore configurations)
2. **Backup implementation files** (`backup.go`, optionally `backup_mirror.go`)

### Define BackupClasses

BackupClasses describe the backup/restore configurations your provider supports.
Each BackupClass maps to a specific backup method (e.g., logical dump, physical snapshot).

```bash
# Add a ProviderManaged BackupClass
provider-sdk add backupclass --name everest-percona-psmdb-operator
```

This creates:
- `definition/backupclasses/<name>/class.yaml` - BackupClass metadata, limits, schema refs
- `definition/backupclasses/<name>/ui.yaml` - UI rendering schema, grouped by modal
- `definition/backupclasses/<name>/types.go` - Go types for backup/restore/PITR config

`provider-sdk generate` renders every class into `charts/<name>/generated/backupclasses/` and also into `definition/backupclasses/zz_generated.backupclasses.{yaml,go}`, a package your provider imports to embed the classes it ships.

#### Execution Mode

Every BackupClass a provider ships is **ProviderManaged**: your provider's `SyncBackup`/`SyncRestore` handle the lifecycle.
  - Supports PITR configuration
  - Supports per-BackupClass limits (maxStorages, maxSchedulesPerStorage, etc.)

Generate writes `executionMode: ProviderManaged` and names your provider in `providerManaged.providerRef`, so `class.yaml` sets neither: the provider in `providerRef` is the one that claims and executes the class, and it cannot change once the class exists. Register the classes you ship when you build the provider, so the runtime knows which classes are yours:

```go
p.BaseProvider = controller.BaseProvider{ProviderName: "percona-server-mongodb", /* ... */}
p.SetShippedBackupClasses(backupclasses.Shipped()) // <module>/definition/backupclasses
```

#### Claims and verdicts

The runtime **claims** every `BackupClass` whose `providerManaged.providerRef` names your provider: it compares the class in the cluster with the class of the same name you ship and sets the class's `Accepted` condition, with the class generation it judged, under the field manager `openeverest-provider/<provider name>`. Classes naming another provider are ignored. A provider that registers no shipped classes claims nothing, so its classes stay `Accepted=Unknown` and unusable.

| `Accepted` | Reason | When |
|---|---|---|
| `True` | `Accepted` | You ship a class of that name and its capabilities (the whole `spec` except `displayName`, `description` and `uiSchema`) equal yours. Administrators may relabel a class; defaults the API server fills in are not a difference. |
| `False` | `UnknownClass` | You ship no class of that name: administrators cannot create variants of your classes. |
| `False` | `SpecDrift` | The capabilities differ; the message names the fields. |
| `Unknown` | `NewerDefinition` / `OlderDefinition` | The class belongs to another release of your provider, as during an upgrade (see the stamp below). |

`provider-sdk generate` stamps every class with your provider release, the chart's `appVersion`, in the annotation `openeverest.io/provider-version`, on the chart manifests and on the classes embedded in the binary alike (a chart without `appVersion` stamps nothing). The runtime compares the stamps before the capabilities: while the chart has installed the new release's class and the old binary still runs, or the other way round, the class is `Unknown` (`NewerDefinition` or `OlderDefinition`), never `SpecDrift`, and it is claimed again once both are on one release. A class without a stamp is compared by capabilities. Run `make generate` after changing `appVersion` so the stamp follows; `make bump VERSION=X.Y.Z` does both, and `go tool provider-sdk verify` fails when a stamp disagrees with `appVersion`.

Core publishes the outcome in `BackupClass.status.providers[]` (`Compatible`, `Pending` or `Incompatible`), and the runtime reads only that, at the class's current generation, never the class's `executionMode`:

- `Compatible`: the Instance uses the class.
- `Pending` (also while nothing is published for the class's generation yet): the admission webhook admits the Instance with a warning, and the reconciler holds it, without calling your provider, with `BackupConfigured=False` and reason `BackupClassPending`, until the class is `Compatible`.
- `Incompatible`, or no entry for your provider: the webhook rejects the Instance and the reconciler reports `BackupClassIncompatible` with the entry's reason, such as `SpecDrift`.

`spec.dataSource` follows the same verdict: an `Incompatible` source class fails seeding, a `Pending` one waits (`BackupClassPending`).

Backups, restores and imports run only for classes that name your provider; the runtime ignores any other class without rejecting it.

#### BackupClass Structure

**`class.yaml`** example:

Update `class.yaml` to set `displayName`, `description`, `providerManaged.pitr`, `limits`, and `backupStorageClasses`.

`backupStorageClasses` is required: it lists the `BackupStorageClass`es (object storage technologies) your engine can write to, each with the authentication modes it supports. Core publishes on every `BackupStorage` which `BackupClass`es can use it, and the UI only offers those storages. `provider-sdk generate` refuses a class without it. Each entry also declares what the engine supports of that storage class:

- **`parametersSchema`**: generate writes the storage class's parameter schema from the openeverest version your `go.mod` pins, closed at the root (`additionalProperties: false`) like a monitoring integration's contract schemas, so a storage setting a parameter newer than your build is reported as unsupported instead of being ignored. Narrow it under `openAPIV3Schema` when the engine supports less: `properties` restrict a parameter (an `enum` to a subset, a stricter `pattern`), `required` adds required ones. Generate refuses a parameter the storage class does not have and an `enum` value outside it.
- **`tls`**: `customCA` and `insecureSkipVerify`, `Supported` when the engine honours that setting of `BackupStorage.spec.tls` and `None` (the default) otherwise. A storage that uses a setting your class does not support cannot be used with it.

```yaml
displayName: "Percona Backup for MongoDB"
description: "Native backup using Percona Server for MongoDB operator"
backupStorageClasses:
  - name: s3
    authModes: [AccessKey]
    parametersSchema:
      openAPIV3Schema:
        properties:
          implementation: {enum: [aws, minio, ceph, other]} # no GCS
    tls:
      customCA: Supported
      insecureSkipVerify: Supported
providerManaged:
  pitr: Supported
  limits:
    maxPITREnabledStorages: 1
    maxStorages: 1
  pitrParametersSchema:
    openAPIV3Schema: PerconaPITRParameters
parametersSchema:
  openAPIV3Schema: PerconaBackupParameters
restoreParametersSchema:
  openAPIV3Schema: PerconaRestoreParameters
```

**`types.go`** example:

```go
package psmdbackup

// PerconaBackupParameters defines backup-time parameters.
// +kubebuilder:object:generate=true
type PerconaBackupParameters struct {
    // Compression enables backup compression
    Compression bool `json:"compression,omitempty"`
}

// PerconaRestoreParameters defines restore-time parameters.
// +kubebuilder:object:generate=true
type PerconaRestoreParameters struct {}

// PerconaPITRParameters defines per-storage PITR parameters.
// +kubebuilder:object:generate=true
type PerconaPITRParameters struct {}
```

### Add Backup and Restore Implementation Files

Use the `provider-sdk add backup` command to scaffold backup implementation files:

```bash
# Add basic backup support
provider-sdk add backup

# Add backup support with mirroring for operator-scheduled backups
provider-sdk add backup --include-mirror
```

This creates:
- `internal/provider/backup.go` - Implements `SyncBackup`, `SyncRestore`, `CleanupBackup`, `CleanupRestore`
- `internal/provider/backup_mirror.go` - (Optional) Implements `Mirror` for operator-scheduled backups

#### If You Don't Need Backups

If you added backup files by mistake or no longer need them:

```bash
rm internal/provider/backup.go
rm internal/provider/backup_mirror.go  # if it exists
```

### Implement the Backup Interface

If your operator supports backups and restores, implement the backup interfaces
to enable OpenEverest's backup management.

#### Backup Interfaces

| Interface | Purpose | Required |
|-----------|---------|----------|
| `BackupProvider` | Sync/cleanup backup and restore CRs | Yes |
| `BackupWatcher` | Watch operator backup resources | Yes |
| `RestoreWatcher` | Watch operator restore resources | Yes |
| `BackupMirror` | Mirror operator-scheduled backups into OpenEverest Backup CRs | Optional |

Implement `BackupProvider`, `BackupWatcher`, and `RestoreWatcher` for basic
backup/restore support. Add `BackupMirror` if your operator creates backups
independently (e.g., scheduled backups) and you want them reflected in OpenEverest.

#### Backup storages

Render the Instance's backup storages into the engine CR during `Sync`. `c.BackupStorages()` returns one `ResolvedBackupStorage` per entry of `spec.backup.storages`, with the runtime's verdict on it:

- `Storage` is the `BackupStorage`, nil when it does not exist.
- `Path` is where the engine writes this Instance's backups inside `Storage.Spec.Location.ObjectStore.Bucket`: `<prefix>/backups/<namespace>/<instance>/<instance-uid>/<storage>`. Write every backup under it (for example a bucket plus a prefix, or `repoN-path: /<path>`), so two Instances, or two storages of one Instance, never share a directory. Never build the path yourself.
- If your engine cannot write under a nested path (Medusa refuses an S3 prefix containing `/`), implement the optional `controller.BackupPathStyleProvider` and return `backupv1.BackupPathFlat`. The runtime then lays every path out as one folder at the root of the bucket, the nested path with each `/` replaced by `_` (`prod_backups_team-a_orders_<uid>_s3-prod` for the prefix `prod`), and uses that same form for `Path`, the location it records in `status.backup.storages[]`, `Backup.status.path` and `c.BackupLocation(backup, bs)`, so render `Path` as it is. A location recorded in the nested form before you declared the style is read as its flat form, so switching is not a location change. An import lists the keys under `backupv1.BackupKeyPrefix(style, bs.Spec.Location)` and records each backup's `external.path` relative to it. Read the data of a backup with `c.BackupLocation`, which honours the style; the free `controller.BackupLocation` is deprecated.
- `Apply()` is true when the entry must be rendered. When it is false, keep whatever the live engine CR already has for the entry, so schedules and PITR keep running against the last configuration that worked (**hold rule**), and don't add an entry the engine does not have yet. The runtime reports the reason in `BackupConfigured` and `status.backup.storages[]`.
- Whether your class can write to the storage is the verdict core publishes in `BackupStorage.status.backupClasses[]`, which the runtime reads only while it is current (the storage, the class and the storage's `BackupStorageClass` unchanged since): `BackupStorageIncompatible` carries an `Incompatible` verdict's reason, such as `ParameterUnsupported`, and `BackupStorageVerdictPending` holds the entry until core publishes a current one.

Read the storage with `c.BackupStorageSettings(bs)`, which returns its class, location, raw `spec.parameters`, authentication mode and the data of its credentials Secret, and decode them with the package of its class: for the `s3` class, `s3.DecodeStorage`. The runtime decodes no class itself, so a provider links only the classes it supports. `s3.DecodeStorage` returns the typed parameters, `s3.Parameters` (`Region`, `EndpointURL` and `Endpoint()`, `ForcePathStyle`, `EffectiveImplementation()`), and the credentials of the storage's auth mode, from the `s3` contract package (`github.com/openeverest/openeverest/backupstorageclasses/v2/s3`). It fails with `backupstorageclasses.ErrUnsupportedParameter` (`github.com/openeverest/openeverest/backupstorageclasses/v2`) when the storage sets a parameter this build does not know; `c.RejectBackupStorage` reports it as `UnsupportedParameter`. To read the bucket itself, for an import, build an S3 client with `github.com/openeverest/openeverest/backupstorageclasses/v2/s3/client`: `client.New(params, creds, tlsConfig)`, with the TLS configuration from `controller.BackupStorageTLSConfig`. That package holds the AWS SDK, so a provider that only renders storages for its engine links none of it. Read TLS with `c.BackupStorageTLS(bs, backupclasses.TLSSupport("<class>", s3.ClassName))`: `TLSSupport` reads the `tls` block of the class's entry, so what the engine does and what the class publishes cannot disagree. When the engine cannot honour something, call `c.RejectBackupStorage(name, err)` and hold the entry. Reject with `controller.ErrImplementationUnsupported` for an `implementation` the engine has no client for. `BackupStorageTLS` already returns `controller.ErrTLSOptionUnsupported`.

```go
func (p *Provider) renderStorages(c *controller.Context, live, desired *operatorv1.MyDatabase) error {
    storages, err := c.BackupStorages()
    if err != nil {
        return err
    }
    for _, s := range storages {
        if s.Apply() {
            err := p.renderStorage(c, s, desired)
            if err == nil {
                continue
            }
            c.RejectBackupStorage(s.Name(), err)
        }
        // Hold rule: copy the entry from the live engine CR, if it is there.
        if block, ok := live.Spec.Backup.Storages[s.Name()]; ok {
            desired.Spec.Backup.Storages[s.Name()] = block
        }
    }
    return nil
}

func (p *Provider) renderStorage(c *controller.Context, s controller.ResolvedBackupStorage, desired *operatorv1.MyDatabase) error {
    st, err := c.BackupStorageSettings(s.Storage)
    if err != nil {
        return err
    }
    params, creds, err := s3.DecodeStorage(s3.Location{Bucket: st.Bucket, Prefix: st.Prefix}, st.Parameters, st.AuthMode, st.Credentials)
    if err != nil {
        return err
    }
    tls, err := c.BackupStorageTLS(s.Storage, backupclasses.TLSSupport("my-backup-class", s3.ClassName))
    if err != nil {
        return err
    }
    _ = creds // mirror into the Secret your operator reads, if it needs other keys
    desired.Spec.Backup.Storages[s.Name()] = operatorv1.BackupStorageSpec{
        Bucket:             s.Storage.Spec.Location.ObjectStore.Bucket,
        Prefix:             s.Path,
        Region:             params.Region,
        EndpointURL:        params.EndpointURL,
        InsecureSkipVerify: tls.InsecureSkipVerify,
    }
    return nil
}
```

#### SyncBackup

Create or update the operator's backup resource, set a controller reference
from the Backup CR to enable owner-based watches, and map operator status to OpenEverest states.

```go
func (p *Provider) SyncBackup(c *controller.Context, backup *backupv1.Backup) (controller.BackupExecutionStatus, error) {
    ob := &operatorv1.MyDatabaseBackup{}
    if err := c.Get(ob, c.Name()); err != nil {
        return controller.BackupExecutionStatus{
            State:   backupv1.BackupStatePending,
            Message: "Waiting for backup to exist",
        }, nil
    }

    if _, err := controllerutil.CreateOrUpdate(c.Context(), c.Client(), ob, func() error {
        // TODO: set spec
        return controllerutil.SetControllerReference(backup, ob, c.Client().Scheme())
    }); err != nil {
        return controller.BackupExecutionStatus{}, err
    }

    exec := controller.BackupExecutionStatus{
        OperatorBackupRef: &common.TypedObjectRef{
            Group: operatorv1.SchemeGroupVersion.Group,
            Kind:  "MyDatabaseBackup",
            Name:  ob.Name,
        },
        State: backupv1.BackupStatePending,
    }

    switch ob.Status.State {
    case "ready":
        exec.State = backupv1.BackupStateSucceeded
        exec.CompletedAt = pointer.To(metav1.Now())
    case "error":
        exec.State = backupv1.BackupStateFailed
        exec.Message = ob.Status.Error
    case "running":
        exec.State = backupv1.BackupStateRunning
    }
    return exec, nil
}
```

#### SyncRestore

Resolve the source Backup CR, create or update the operator's restore resource
with a controller reference, and map operator status to OpenEverest states.

```go
func (p *Provider) SyncRestore(c *controller.Context, restore *backupv1.Restore) (controller.RestoreExecutionStatus, error) {
    backup := &backupv1.Backup{}
    if err := c.Get(backup, restore.Spec.DataSource.BackupName); err != nil {
        return controller.RestoreExecutionStatus{
            State: backupv1.RestoreStateFailed,
            Message: fmt.Sprintf("source Backup %q not found", restore.Spec.DataSource.BackupName),
        }, nil
    }

    or := &operatorv1.MyDatabaseRestore{ObjectMeta: metav1.ObjectMeta{Name: restore.Name, Namespace: restore.Namespace}}
    if _, err := controllerutil.CreateOrUpdate(c.Context(), c.Client(), or, func() error {
        // TODO: set spec
        return controllerutil.SetControllerReference(restore, or, c.Client().Scheme())
    }); err != nil {
        return controller.RestoreExecutionStatus{}, err
    }

    exec := controller.RestoreExecutionStatus{
        OperatorRestoreRef: &common.TypedObjectRef{
            Group: operatorv1.SchemeGroupVersion.Group,
            Kind:  "MyDatabaseRestore",
            Name:  or.Name,
        },
        State: backupv1.RestoreStatePending,
    }

    switch or.Status.State {
    case "ready":
        exec.State = backupv1.RestoreStateSucceeded
        exec.CompletedAt = pointer.To(metav1.Now())
    case "error":
        exec.State = backupv1.RestoreStateFailed
        exec.Message = or.Status.Error
    case "running":
        exec.State = backupv1.RestoreStateRunning
    }
    return exec, nil
}
```

#### CleanupBackup

Delete the operator backup resource. For `DeletionPolicy: Retain`, remove
storage-protection finalizers before deletion to preserve backup data. Return
`true` only when fully deleted, `false` to requeue.

```go
func (p *Provider) CleanupBackup(c *controller.Context, backup *backupv1.Backup) (bool, error) {
    ob := &operatorv1.MyDatabaseBackup{}
    err := c.Get(ob, backup.Name)
    if apierrors.IsNotFound(err) {
        return true, nil
    }
    if err != nil {
        return false, err
    }

    if backup.Spec.DeletionPolicy == backupv1.BackupDeletionPolicyRetain {
        // TODO: remove storage protection finalizer
    }

    if ob.DeletionTimestamp.IsZero() {
        return false, c.Delete(ob)
    }
    return false, nil
}
```

#### CleanupRestore

Delete the operator restore resource. Return `true` when fully deleted, `false` to requeue.

```go
func (p *Provider) CleanupRestore(c *controller.Context, restore *backupv1.Restore) (bool, error) {
    or := &operatorv1.MyDatabaseRestore{}
    err := c.Get(or, restore.Name)
    if apierrors.IsNotFound(err) {
        return true, nil
    }
    if err != nil {
        return false, err
    }
    if or.DeletionTimestamp.IsZero() {
        return false, c.Delete(or)
    }
    return false, nil
}
```

#### BackupMirror (Optional)

The runtime invokes `Mirror()` for operator backup events. Return a Backup CR
to create it idempotently, or `nil` to skip (on-demand backups, missing Instance,
or backups when Instance has no backup configuration).

```go
func (p *Provider) Mirror(ctx context.Context, c client.Client, obj client.Object) (*backupv1.Backup, error) {
    ob, ok := obj.(*operatorv1.MyDatabaseBackup)
    if !ok {
        return nil, nil
    }

    // TODO: check backup is produced by scheduled task

    inst := &oecorev1.Instance{}
    err := c.Get(ctx, client.ObjectKey{Namespace: ob.Namespace, Name: ob.Spec.ClusterName}, inst)
    if err != nil || inst.Spec.ProviderRef.Name != p.Name() {
        return nil, nil
    }

    return &backupv1.Backup{
        ObjectMeta: metav1.ObjectMeta{Name: ob.Name, Namespace: ob.Namespace},
        Spec: backupv1.BackupSpec{
            // TODO: set spec from from your backup
        },
    }, nil
}

func (p *Provider) OperatorBackupType() client.Object { return &operatorv1.MyDatabaseBackup{} }
```

#### Watch Configuration

Register watches so operator backup/restore status changes trigger reconciliation.
Use `WatchOwned` for resources with controller references set by Sync methods.

```go
func (p *Provider) BackupWatches() []controller.WatchConfig {
    return []controller.WatchConfig{
        controller.WatchOwned(&operatorv1.MyDatabaseBackup{}),
    }
}

func (p *Provider) RestoreWatches() []controller.WatchConfig {
    return []controller.WatchConfig{
        controller.WatchOwned(&operatorv1.MyDatabaseRestore{}),
    }
}
```

#### Provider Setup

Register backup schemes and add compile-time interface checks.

```go
func New() *Provider {
    return &Provider{
        BaseProvider: controller.BaseProvider{
            ProviderName: common.ProviderName,
            SchemeFuncs: []func(*runtime.Scheme) error{
                operatorv1.SchemeBuilder.AddToScheme,
                backupv1.SchemeBuilder.AddToScheme,
            },
            WatchConfigs: []controller.WatchConfig{
                controller.WatchOwned(&operatorv1.MyDatabase{}),
            },
        },
    }
}

// Compile-time interface checks
var _ controller.BackupProvider = (*Provider)(nil)
var _ controller.BackupWatcher = (*Provider)(nil)
var _ controller.RestoreWatcher = (*Provider)(nil)
var _ controller.BackupMirror = (*Provider)(nil)  // Optional
```

#### RBAC

`provider-sdk add backup` writes these markers into `internal/provider/backup.go`; add them to `rbac.go` if you wrote the backup files yourself:

```go
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups/finalizers,verbs=update
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses;backupstorageclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses/status,verbs=patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupstorages,verbs=get;list;watch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=restores,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=restores/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=restores/finalizers,verbs=update
```

`backupclasses/status` lets the runtime claim your classes, and `backupstorageclasses` lets it check that a storage's published verdict is current. `backups/finalizers` and `restores/finalizers` let you make the Backup or Restore the controller owner of your operator's objects: `SetControllerReference` sets `blockOwnerDeletion`, which OpenShift rejects without them. Run `make generate` to update manifests.

---

## Configure RBAC

RBAC permissions are declared using
[kubebuilder markers](https://book.kubebuilder.io/reference/markers/rbac)
in `internal/provider/rbac.go`.

### Base RBAC (pre-configured)

The scaffold includes base RBAC for the provider runtime:
- Instances, Providers (read/update)
- Leases (leader election)
- Events (recording)
- Secrets — the runtime writes the connection details returned by `Status()`
  into the Instance's connection Secret. Without it every reconcile that
  reports connection details fails: the Instance never becomes `Ready`, and
  after a minute it reports `ReconcileError`.
- The startup gate — before it starts its controllers, a new build of the
  provider checks that the installed OpenEverest supports the version it is
  built against (see
  [Compatibility with OpenEverest](#compatibility-with-openeverest)). It reads
  the versions OpenEverest supports on the `providers.core.openeverest.io`
  CRD, and once it starts, records its version on its `Provider`'s
  `status.contractVersion`, so that a restart of the same build starts without
  the check. `provider-runtime` cannot declare these rules itself, as
  controller-gen does not read the RBAC markers of a dependency, so the
  scaffolded `rbac.go` declares them, with the name of your `Provider`
  (`common.ProviderName`):

  ```go
  // +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
  // +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=my-database,verbs=patch
  ```

  It also records Events on the `Provider`, with the `events.k8s.io` rule
  above. Keep these rules if you rewrite `rbac.go`, and add them to a provider
  scaffolded before they were: `go tool provider-sdk verify` fails on a chart
  whose `ClusterRole` lacks them.

A held build stays alive but unready: its pod runs, `/healthz` answers and
`/readyz` does not, so under the chart's default `RollingUpdate` the pods of
the previous build keep serving. Keep the scaffolded readiness probe on
`/readyz`: a pod without one counts as ready while it waits, and the rollout
removes the previous build. The held build logs why, records a Warning Event
on its `Provider` (`kubectl describe provider <name>`), and reads the CRD
again every 15 seconds, so it starts by itself once OpenEverest is upgraded.
The Event's reason says why it waits, e.g. `CoreTooOld`, whose message names
the OpenEverest to install, or `ReadFailed`, whose message carries the error,
such as `forbidden` when the rules above are missing.

### Adding Provider-Specific RBAC

Add markers for your operator's resources:

```go
// Operator primary resource
// +kubebuilder:rbac:groups=psmdb.percona.com,resources=perconaservermongodbs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=psmdb.percona.com,resources=perconaservermongodbs/status,verbs=get
// +kubebuilder:rbac:groups=psmdb.percona.com,resources=perconaservermongodbs/finalizers,verbs=update

// Core Kubernetes resources your provider manages
// +kubebuilder:rbac:groups="",resources=secrets;configmaps;services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
```

**Common resources to consider:**
- Operator CRDs (main resource, backups, restores)
- Secrets (connection strings, credentials)
- ConfigMaps (operator config)
- Services (database endpoints)
- PersistentVolumeClaims (storage)
- Pods (`get`, `list`, `watch`) — the runtime counts the pods labelled with
  `c.PodLabels` and reports their crash loops and scheduling failures; see
  [What the runtime does for you](#what-the-runtime-does-for-you)

After adding markers, run `make generate` to regenerate RBAC manifests.

---

## Generate, run and test

### Make Targets

| Target                  | Description                                                |
|-------------------------|------------------------------------------------------------|
| `make run`              | Run the provider locally                                   |
| `make generate`         | Run all code generation (RBAC + Helm sync + provider spec) |
| `make manifests`        | Generate RBAC from kubebuilder markers                     |
| `make build`            | Build the provider binary                                  |
| `make docker-build`     | Build the container image                                  |
| `make helm-install`     | Deploy with Helm                                           |
| `make helm-template`    | Render Helm templates locally (dry-run)                    |
| `make test-unit`        | Run unit tests                                             |
| `make test-integration` | Run chainsaw integration tests                             |
| `make verify`           | Check generated files are up-to-date and the chart is stamped (CI) |
| `make lint`             | Run golangci-lint                                          |
| `make tools-update`     | Update the development tools of `tools/go.mod`             |
| `make dev-up`           | Create a k3d cluster and start the Tilt dev environment    |
| `make dev-down`         | Stop Tilt (keeps the cluster)                              |
| `make dev-destroy`      | Stop Tilt and delete the k3d cluster                       |

### Code Generation

```bash
# Generate everything: RBAC manifests, provider spec, Helm chart files
make generate
```

This runs:
1. `controller-gen` → `config/rbac/role.yaml` (from kubebuilder markers)
2. `helm-sync-rbac` → `charts/.../generated/rbac-rules.yaml`
3. `go generate` → `charts/.../generated/provider-spec.yaml` (from definition/), and
   the OpenEverest stamp in `Chart.yaml` (see
   [Compatibility with OpenEverest](#compatibility-with-openeverest))

Nothing needs installing first. controller-gen, yq and golangci-lint are pinned in
`tools/go.mod`, apart from the provider's dependencies, and the Makefile runs them as
`go tool -modfile=tools/go.mod <tool>`: a tool that needs a newer `k8s.io` or
`golang.org/x` module never raises the version the provider builds with. provider-sdk is
the one tool of the main `go.mod`, run as `go tool provider-sdk`, so that it links the
OpenEverest modules the provider is built against, whose contract version it stamps.

### Rendering the chart without a cluster

`generate` and `verify` render the chart, with its subcharts, as a fresh
install with its default values would, but without a cluster: `lookup` finds
nothing, and the cluster serves

- the APIs of Kubernetes;
- the APIs of the CRDs in the `crds/` directories of your chart and of the
  subcharts it enables, which Helm installs before it renders. The CRDs a
  template renders are applied with the rest of the release, after the render,
  so they are not served;
- the API versions your `Chart.yaml` lists in the annotation
  `openeverest.io/api-versions`.

Operator charts often refuse to render without the API of a prerequisite,
which they look up in `.Capabilities.APIVersions`. Once `make helm-deps` has
built such a dependency, `make generate` and `make verify` fail on it the way
`helm template` does without `--api-versions`. List the API versions of the
chart's prerequisites in the annotation, separated by commas, each in the form
the templates check, `group/version` or `group/version/Kind`, as
`helm template --api-versions` takes them:

```yaml
# charts/<provider-name>/Chart.yaml
annotations:
  # The bundled operator chart requires cert-manager.
  openeverest.io/api-versions: cert-manager.io/v1/Certificate
```

The annotation ships with the chart, so it also tells whoever renders the chart
without a cluster what to pass, to `helm template --api-versions` or to Argo
CD's `spec.source.helm.apiVersions`. `generate` and `verify` also take
`--api-versions`, which adds API versions for one run, as Helm's flag does.

### Rapid Iteration with Tilt (recommended)

The scaffolded project ships with a [Tilt](https://tilt.dev/) setup under
`dev/` that gives you a full provider development loop with live reload. It
installs the latest released OpenEverest core (server + controller + CRDs) and
then builds and deploys your provider — you do **not** need a local checkout of
the core.

Prerequisites: Docker, kubectl, Helm, [k3d](https://k3d.io/), and
[Tilt](https://docs.tilt.dev/install.html).

```bash
# (Optional) configure the environment
cp dev/.env.example dev/.env

# Create the local cluster and start Tilt
make dev-up
```

Tilt opens its dashboard at <http://localhost:10350>. Once everything is green:

- The Everest UI/API is available at <http://localhost:8080>
  (default credentials: `admin` / `admin`).
- Apply an example Instance to exercise the provider:

  ```bash
  kubectl apply -f examples/instance-example.yaml
  kubectl get instances -w
  ```

Editing any provider Go code triggers a fast rebuild and live-updates the
running pod without recreating it.

Tear down with `make dev-down` (keeps the cluster) or `make dev-destroy`
(also deletes the cluster).

**Configuration** is done via `dev/.env` (see `dev/.env.example`). Common
options:

| Variable | Default | Description |
|----------|---------|-------------|
| `INSTALL_OPENEVEREST` | `true` | Install the released OpenEverest core. |
| `OPENEVEREST_VERSION` | `2.0.0-alpha.2` | Core chart version to install. |
| `OPENEVEREST_NAMESPACE` | `openeverest-system` | Namespace the OpenEverest core is installed into. |
| `PROVIDER_NAMESPACE` | `default` | Namespace for the provider + DB operator. |
| `ENABLE_SEAWEEDFS` | `false` | Deploy SeaweedFS + a `BackupStorage` CR for backups. |

> **Note:** `OPENEVEREST_VERSION` is an exact version: the core release that
> `go.mod` requires. While OpenEverest v2 is in pre-release, the Helm repository
> only publishes pre-release tags, which Helm's default "latest" resolution
> skips — it would install v1, whose CRDs a v2 provider cannot use. A range such
> as `>=2.0.0-0 <3.0.0` does not help either: SemVer sorts pre-release labels
> alphabetically, so `2.0.0-dev.4` ranks above `2.0.0-alpha.2`. Move it
> together with the core version in `go.mod`.

**Developing against a core you build from source:** run the core's own Tilt
instance, then start the provider Tilt instance on a different port with
`INSTALL_OPENEVEREST=false`:

```bash
INSTALL_OPENEVEREST=false tilt up -f dev/Tiltfile --port 10351
```

The two instances manage disjoint Kubernetes objects, so they run side by side
without conflicting. See `dev/README.md` in your generated project for details.

### Local Testing

```bash
# Create a local cluster
make k3d-cluster-up

# Install prerequisites (OpenEverest CRDs, operator)
kubectl apply -f https://raw.githubusercontent.com/openeverest/openeverest/main/api/crds/core.openeverest.io_providers.yaml
kubectl apply -f https://raw.githubusercontent.com/openeverest/openeverest/main/api/crds/core.openeverest.io_instances.yaml
# Install your operator...

# Deploy the provider with Helm
make helm-install

# Or run locally for development
make run

# Apply a test instance
kubectl apply -f examples/instance-example.yaml

# Check status
kubectl get instances
kubectl get providers
```

### Integration Tests

The scaffolded project ships a [chainsaw](https://kyverno.github.io/chainsaw/)
test skeleton under `test/integration/` plus CI wiring:

- `test/integration/core/` — a suite skeleton that verifies the provider
  deployment and contains commented-out lifecycle steps (create Instance →
  assert operator CR → simulate readiness → assert `phase: Provisioned` and
  the `Ready` condition → delete) to enable as you implement the provider.
- `.github/workflows/ci.yaml` — runs lint, build, unit tests, generated-file
  verification, Helm lint, and each integration suite on every PR.
- `.github/workflows/integration-test.yaml` — a reusable workflow that
  provisions a k3d cluster, builds and deploys the provider and the
  OpenEverest controller, and runs one suite via its Make target.

```bash
# Install chainsaw locally
go install github.com/kyverno/chainsaw@latest

# Run all suites / a single suite
make test-integration
make test-integration-core
```

See `test/integration/README.md` in your generated project for conventions
(numbered step files, simulating the operator by patching CR statuses, adding
new suites). For a complete real-world example, see the
[provider-percona-server-mongodb suites](https://github.com/openeverest/provider-percona-server-mongodb/tree/main/test/integration).

### CI Verification

```bash
# Verify generated files are up-to-date and the chart is stamped
make verify
```

`make verify` regenerates everything, fails if that changed a committed file,
then runs `go tool provider-sdk verify` (see
[Compatibility with OpenEverest](#compatibility-with-openeverest)).

### Deployment with Helm

```bash
# Install
helm install <provider-name> charts/<provider-name>/ --create-namespace

# Upgrade
helm upgrade <provider-name> charts/<provider-name>/

# Uninstall
helm uninstall <provider-name>
```

---

## Release and publish

Scaffolded providers ship with a standardized CI/CD pipeline so every OpenEverest
provider is built, versioned, and published the same way. Three workflows under
`.github/workflows/` drive it, backed by the chart `Makefile`.

### The Chart Makefile

`charts/<provider-name>/Makefile` stamps the chart version and image into the
chart before it is packaged. It exposes:

| Target          | Purpose                                                                 |
|-----------------|-------------------------------------------------------------------------|
| `release`       | Stamp `Chart.yaml` version + point `values.yaml` at the image |
| `deps`          | Run `helm version` and (if you bundle an operator subchart) add its repo + resolve dependencies |

Pass the version via `VERSION`, e.g. `make release VERSION=1.2.3`.

The provider release, the `Chart.yaml` `appVersion`, is not stamped here: it is
committed with `make bump` before the tag (see [Cutting a Release](#cutting-a-release)).

> **Bundling an operator subchart?** Uncomment the dependency block in
> `charts/<provider-name>/Chart.yaml` and add the matching
> `helm repo add` + `helm dependency update .` lines to the `deps` target so the
> subchart can be resolved during release. Providers without a subchart need no
> changes — `deps` is a no-op beyond `helm version`. If the subchart requires
> an API of the cluster, such as cert-manager's, list it in `Chart.yaml` (see
> [Rendering the chart without a cluster](#rendering-the-chart-without-a-cluster)).

### Workflows

| Workflow            | Trigger                     | What it does                                                                 |
|---------------------|-----------------------------|-----------------------------------------------------------------------------|
| `ci.yaml`           | Pull request                | Lint, build, unit tests, generated-file verification, Helm lint, integration |
| `integration-test.yaml` | Called by `ci.yaml`     | Reusable workflow: provisions k3d, deploys the provider, runs one test suite |
| `build.yaml`        | Push to `main` and tag push | Builds and pushes the multi-arch provider image (with attestations on tags)  |
| `release.yaml`      | `build.yaml` success on tag | Packages the chart, pushes it to GHCR as an OCI artifact, creates the release |

### Cutting a Release

Releases are tag-driven — pushing a `vX.Y.Z` tag runs everything, with no
manual workflow dispatch required — but the tag must point at a commit that is
already stamped with the release.

1. Bump the release and commit it, through a pull request like any other change:

   ```bash
   make bump VERSION=X.Y.Z
   git commit -s -am "chore: release X.Y.Z"
   ```

   `make bump` sets `version` and `appVersion` in `Chart.yaml` and runs
   `make generate`, which stamps the release into the Provider's
   `spec.release.version` and into every BackupClass, both the chart's and
   those the binary embeds. The image is built from the tagged commit and the
   chart is packaged from it, so stamping only one of them at release time
   would publish a chart whose BackupClasses the image never accepts. A
   pre-release (`X.Y.Z-rc1`) needs its own bump commit too.
2. Create and push a tag on that commit:
   - `vX.Y.Z` for a stable release (image tagged `X.Y.Z` and `latest`, chart + release published).
   - `vX.Y.Z-rc1` / `vX.Y.Z-dev` (contains a `-`) for a pre-release (no `latest` tag).

   ```bash
   git tag vX.Y.Z
   git push origin vX.Y.Z
   ```
3. The tag triggers `build.yaml`, which first runs
   `go tool provider-sdk verify --release --version X.Y.Z` and fails, before
   building anything, unless the commit is stamped with `X.Y.Z`. It then builds
   and pushes the multi-arch image (with attestations). Once that succeeds,
   `release.yaml` runs: it verifies the README compatibility table covers the
   release's minor series, runs the same check, and with `--image` also checks
   that the chart and the image are built against the same released OpenEverest
   (see [Compatibility with OpenEverest](#compatibility-with-openeverest)). It
   then packages the chart, pushes it to GHCR as an OCI artifact, and creates
   the GitHub release.
4. Users then install the chart with:

   ```bash
   helm install <provider-name> \
     oci://ghcr.io/<owner>/charts/<provider-name> \
     --version X.Y.Z --create-namespace
   ```

> **Compatibility table is release-blocking.** The release job fails if the README
> compatibility table has no row for the tag's minor series (e.g. tagging `v0.2.0`
> while the table only lists `0.1.x`). Add the row — with the OpenEverest / operator /
> Kubernetes versions you've actually validated — in the PR that bumps the dependency,
> not at release time.

> **Shape defaults are frozen from v2.0 to v2.1.** From your provider's first
> release built for OpenEverest v2.0.0 until its first release built for v2.1,
> a release must not change what an Instance gets for a field it leaves unset,
> other than capacity: replicas, topology, shard count, proxy type, which
> components exist, sidecar resources and internal volume sizes. That covers your
> Go code and, for the fields you leave to the operator, the defaults of the
> operator version you bundle, so an operator or `crVersion` bump must not
> change them either. Running databases are synced with these values, so
> changing one silently reshapes or restarts them. If a value proves harmful (it
> can't be scheduled, loses data or weakens security), it may change, with a
> breaking-change release note that tells users to set the value explicitly
> before upgrading to keep the old one.
>
> Capacity is not frozen because it is never defaulted: the engine's
> `storage.size` is required, and unset `resources` mean no requests or limits.
> Put capacity suggestions in a default `ClusterInstancePreset` per topology,
> named in the Provider's `spec.topologies.<name>.defaultPreset`.
> Presets, schema `default`s and uiSchema may change between releases, since
> clients write their values into the Instance at create and a change affects
> only new Instances; keep uiSchema pre-fills equal to the default preset. The
> rule comes from OpenEverest's
> [release process](https://github.com/openeverest/openeverest/blob/main/RELEASE.md#providers-plugins-and-other-components)
> and the [Instance defaulting spec](https://github.com/openeverest/specs/blob/main/specs/015-instance-defaulting.md).

### Keep `main` releasable

Keep your provider's `main` building, testing and releasing against the latest
released OpenEverest, so you can tag it at any time: `go.mod` requires the
OpenEverest and provider-sdk **tags** of that release, and CI and the dev
environment install it. The OpenEverest providers follow this rule.

When a change needs an OpenEverest that isn't released yet, require a commit of
OpenEverest's `main` (a pseudo-version) in a draft pull request, and hold it
until that OpenEverest is released. Then rebase it, require the released tags,
run `make generate`, and merge it. Requiring OpenEverest's `main` on your own
`main` makes sense only in the last days before an OpenEverest release that your
own release follows straight after; while that release is weeks away, a build
from `main` targets an OpenEverest your users can't install yet.

### Compatibility with OpenEverest

A provider is built against one OpenEverest: the core version its `go.mod`
requires. OpenEverest publishes the range of versions it serves, and refuses
or flags a provider built for a newer OpenEverest than it is, or for one older
than it still serves. You never write that version yourself: `make generate`
stamps it, so it cannot drift from the code the provider is built against.

- `Chart.yaml` gets the annotation `openeverest.io/contract-version`, with the
  version of the OpenEverest the provider is built against.
- The generated BackupClasses carry the same annotation.
- `templates/_openeverest_contract.tpl` defines the helper
  `openeverest.contract.annotations`, which renders the annotation from
  `Chart.yaml`. `templates/provider.yaml` and
  `templates/clusterinstancepresets.yaml` include it, and so must any other
  object OpenEverest interprets that you add to the chart by hand
  (`BackupStorageClass`, `MonitoringClass`, `ClusterInstancePreset`). Presets
  are stamped because they are written for your parameter schemas: the
  presets of a newer build must not land next to an older `Provider`. Inside a
  `range`, pass the root context, `$`:

  ```yaml
  metadata:
    annotations:
      {{- include "openeverest.contract.annotations" . | nindent 4 }}
  ```

The helper also renders the annotations set in the chart value
`openeverest.annotations`, empty by default, so that whoever installs the
chart can annotate these objects for the tool that applies it. The scaffolded
`templates/backupclasses.yaml` renders the generated BackupClasses with
`openeverest.contract.generatedObject`, which adds them too. Keys under
`openeverest.io/` belong to the chart and to OpenEverest: the helpers fail the
render on one. The chart sets no annotation for any tool itself. With Argo CD, for example, to apply these
objects before your `Deployment`, which is at sync wave `0`:

```yaml
openeverest:
  annotations:
    argocd.argoproj.io/sync-wave: "-1"
```

The same `openeverest:` block holds where OpenEverest is: `openeverest.url`,
the API server's in-cluster URL, and `openeverest.namespace`, the namespace
OpenEverest runs in. The scaffolded `templates/deployment.yaml` passes them to
the provider as `OPENEVEREST_URL` and `OPENEVEREST_NAMESPACE` when they are
set, and always sets `POD_NAMESPACE`. Left empty, OpenEverest is taken to run
in the release's namespace, behind its default Service; `contract.LocateCore`
applies that precedence for code that needs it ([ENVIRONMENT.md](../api/contract/ENVIRONMENT.md#extensions-finding-core)).
Keep the block open to keys the chart doesn't know: no
`additionalProperties: false` under `openeverest` if you add a
`values.schema.json`, because installers may set more keys there later.

Ordering is a convenience, not what keeps an incompatible build from running:
`provider-runtime` does that. A build for an OpenEverest the cluster does not
serve stays unready until the installed OpenEverest supports it, whichever
tool applies the chart; [Base RBAC](#base-rbac-pre-configured) lists the rules
it needs for that and shows what a held build looks like.

The stamp is the version of the core that `provider-sdk` links. Run as
`go tool provider-sdk`, which `go generate` and the Makefile do, it builds
with your module, so that is the core your `go.mod` requires. A separately
installed `provider-sdk` may link another core; `generate` and `verify` then
refuse to run rather than stamp the wrong value. When your `go.mod` replaces
the core with a local directory, they warn and stamp the version of that tree.

After generating, `provider-sdk` prints the oldest OpenEverest the build works
with. Built against an unreleased OpenEverest (a `go.mod` that requires a
commit of core rather than a release) whose contract has changed since the
last release, the stamp is a development value, and it says that the provider
cannot be published until that OpenEverest is released. OpenEverest's `main`
branch carries one between releases, which sorts after the last release and
before any release that can follow it:

- `R.next` after a pre-release `R`, such as `2.0.0-alpha.1.next`: SemVer sorts
  nothing between two pre-releases but `R` with more identifiers;
- `X.(Y+1).0-alpha.0` after a release `X.Y.Z`, such as `2.1.0-alpha.0`:
  patches come from release branches, so `main` builds the next minor release.

No OpenEverest release is ever named either way. Core builds such as
`2.0.0-dev.4` are releases, not development values.

`make generate` also writes `templates/openeverest-compat-check.yaml`, which
makes the install fail, before anything is applied, when the OpenEverest in the
cluster does not serve the chart's stamp. It reads the range of versions
OpenEverest serves from the annotations of the CRDs of the objects the chart
applies (the `Provider`, plus `BackupClass` and the others when the chart
renders them), and checks the stamp against the range all of them serve. The
message names the OpenEverest the provider needs:

```
Error: INSTALLATION FAILED: execution error at (provider-my-database/templates/openeverest-compat-check.yaml:8:4):
provider-my-database 0.3.0 needs OpenEverest 2.1.0 or later; this cluster runs OpenEverest 2.0.1.
To install it anyway on this OpenEverest, set compatibility.acknowledge.coreVersion=2.0.1.
```

- Failing the render rather than a pre-install hook leaves no failed Helm
  release behind, so installing again after upgrading OpenEverest just works.
- Without access to a cluster (`helm template`, a client-side dry run, Argo CD)
  the check finds no CRD and passes, as it does when OpenEverest is not
  installed. It also passes when the chart has no stamp, when the range is
  malformed, and while the CRDs disagree on the range, as during an
  OpenEverest upgrade. A stamp that is present but not a SemVer 2.0.0 version
  fails once a CRD publishes a range.
- Upgrading an installed release whose `Provider` carries the same stamp, e.g.
  to change values, is never blocked.
- `compatibility.acknowledge.coreVersion` installs anyway. It names an
  OpenEverest release `A`, and holds while the contract version the CRDs
  publish (`openeverest.io/contract-version`) ≤ `A` ≤ the version of the
  OpenEverest that is installed (their `openeverest.io/version` label). So it
  survives the patch releases that keep the contract, expires with the first
  OpenEverest release that changes it, when what the user accepted changes,
  and set ahead of an upgrade, in Git for example, does nothing until that
  release is installed. The chart writes it on its objects as
  `openeverest.io/compatibility-acknowledged`, and `provider-runtime` reads it
  on the `Provider`, where it lets a build start that would otherwise wait:
  `openeverest.contract.annotations` renders it, and the scaffolded
  `templates/backupclasses.yaml` renders the generated BackupClasses with
  `openeverest.contract.generatedObject`, which adds it. The scaffolded
  `values.yaml` documents it.
- An OpenEverest admin can acknowledge the provider on the OpenEverest side
  instead: the OpenEverest chart publishes the list on its CRDs, as
  `openeverest.io/acknowledged-extensions: <name>@<release>,…`, where `<name>`
  is the name of the provider's `Provider`. Each entry follows the same rule,
  and a list that does not parse acknowledges nothing.
- OpenEverest's `openeverest.io/incompatible-plugins` policy only concerns
  `Plugin`s, which a provider chart does not render, so it does not apply.

The check reads the CRDs as the user installing the chart, so a user who may
not `get` them cannot install it; the OpenEverest chart grants that to every
authenticated user.

`go tool provider-sdk verify` renders the chart with its default values,
without a cluster (see
[Rendering the chart without a cluster](#rendering-the-chart-without-a-cluster)),
and checks that `Chart.yaml` and every `Provider`,
`BackupClass`, `BackupStorageClass`, `MonitoringClass` and
`ClusterInstancePreset` it renders carry the stamp. It also checks that the
generated templates are those of this `provider-sdk`, and, rendering again
with `compatibility.acknowledge.coreVersion` set, that the acknowledgement
reaches every stamped object, and that the chart's `ClusterRole` allows what
the startup gate needs (see [Base RBAC](#base-rbac-pre-configured)); a chart
that renders no `ClusterRole` leaves that to whoever installs it and is not
checked. `make verify` runs it in CI. The release workflow runs
`go tool provider-sdk verify --release` before packaging the chart, which also
fails on a development value and on a `go.mod` that replaces OpenEverest: a
release tells users the oldest OpenEverest it works with, so that OpenEverest
must be one they can install. It accepts a commit of OpenEverest's `main` (a
pseudo-version) while `main`'s contract is still that of a release, since the
stamp then names that release; keep such a requirement to the days just before
an OpenEverest release (see [Keep `main` releasable](#keep-main-releasable)).

The release workflow also passes `--image` with the image the tag built, so
`verify` fails unless the chart deploys that image and, on every platform of
the image, its binary links the very core version `go.mod` requires (and with
the checksum `go.sum` records). `provider-runtime`'s startup gate checks the
contract version of the core the binary links, while OpenEverest and the
chart's own check read the stamp: an image built from another commit, or from
a stale build cache, could carry another contract than the chart says, and the
two would decide differently. The stamp is the contract version of the core
`go.mod` requires, and a core version, a pseudo-version too, is a single tree
with a single contract version, so an image that links that version carries the
contract the chart is stamped with; comparing versions needs neither that tree
nor anything the binary would have to report. `verify` reads the binary's Go
build information, what `go version -m` prints, straight from the registry,
without a container runtime, with the credentials `docker login` stores. To try
it locally, push the image to a registry on `localhost`, which it reaches over
plain HTTP, and point the chart at it:

```bash
docker run -d -p 5000:5000 registry:2
docker build -t localhost:5000/<provider-name>:0.1.0 . && docker push localhost:5000/<provider-name>:0.1.0
make -C charts/<provider-name> release VERSION=0.1.0 IMAGE_PREFIX=localhost:5000
go tool provider-sdk verify --image localhost:5000/<provider-name>:0.1.0
git checkout charts/<provider-name>   # undo what make release stamped
```

### Images and Registry

Both the image and the chart are published under the repository owner's GHCR
namespace — `ghcr.io/<owner>/<provider-name>` and
`oci://ghcr.io/<owner>/charts/<provider-name>` — using
`${{ github.repository_owner }}`, so a scaffolded provider publishes to the right
place with no manual edits. `IMAGE_PREFIX` in the chart `Makefile` is only the
local-dev default (`ghcr.io/openeverest`) and is overridden by the workflow.

---

## Define ClusterInstancePresets

Presets are optional. They are cluster-scoped `ClusterInstancePreset` CRs that ship with your provider's Helm chart,
giving users ready-made configurations they can select when creating an Instance
instead of filling in every field manually. Each preset is rendered from
`charts/<provider-name>/templates/clusterinstancepresets.yaml` using entries in `values.yaml`.

### How Presets Work

ClusterInstancePresets are defined in `charts/<provider-name>/values.yaml` under the `presets:` key
and deployed as `ClusterInstancePreset` Kubernetes resources when the Helm chart is installed.
The final resource name is `<shortName>-<preset.name>` (e.g., `psmdb-standalone`).
The template stamps each preset with the OpenEverest the provider is built against, like the
`Provider` (see [Compatibility with OpenEverest](#compatibility-with-openeverest)); keep the
`openeverest.contract.annotations` include if you rewrite it.

```
values.yaml presets:   →   clusterinstancepresets.yaml template   →   InstancePreset CR
  name: standalone                     (Helm render)                  standalone-psmdb
  enabled: true
  spec: ...
```

### Defining Presets

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Preset name prefix — combined with `shortName` to form the resource name |
| `enabled` | bool | Set to `false` to exclude this preset from the rendered chart |
| `spec` | object | `ClusterInstancePresetSpec` (provider, version, topology, components, etc.) |

Edit `charts/<provider-name>/values.yaml` and populate the `presets:` array:

```yaml
# charts/<provider-name>/values.yaml
presets:
  - name: standalone
    enabled: true
    spec:
      provider: my-provider
      version: "8.0.12"
      topology:
        type: standalone
      components:
        engine:
          replicas: 1
          resources:
            limits:
              cpu: "1"
              memory: 2Gi
          storage:
            size: 25Gi
```

The `spec` field is the full `ClusterInstancePresetSpec` — the same structure as
`Instance.spec`. 

**Important distinction:**
- **Cluster-scoped resources** CAN be set directly in the preset
- **Namespace-scoped resources** (like secret names, ConfigMap names) MUST be left empty

**Example preset spec:**

```yaml
# charts/<provider-name>/values.yaml
presets:
  - name: production
    enabled: true
    spec:
      provider: my-provider
      version: "8.0.12"
      topology:
        type: replicaSet
      components:
        engine:
          replicas: 3
          resources:
            limits:
              cpu: "2"
              memory: 8Gi
          storage:
            size: 100Gi
          configuration:
            secretRef:
              name: ""                # Namespace-scoped - MUST be empty
```

---

## Define Secrets and ConfigMaps

Providers can declare custom Secret and ConfigMap types that users can create
through the OpenEverest UI. These definitions tell OpenEverest what data keys
are expected and how to render the creation form.

### Define Secret Types

Use the `provider-sdk add secret` command to scaffold a new secret type:

```bash
# Add a credentials secret type
provider-sdk add secret --name credentials

# Add a TLS certificates secret type
provider-sdk add secret --name tls-certificates
```

This creates:
- `definition/secrets/<name>/definition.yaml` — Schema configuration
- `definition/secrets/<name>/ui.yaml` — UI rendering hints
- `definition/secrets/<name>/types.go` — Go types for secret data schema

#### Secret Definition Structure

**`definition.yaml`** example:

```yaml
# definition/secrets/credentials/definition.yaml
# Kubernetes Secret type; defaults to Opaque. Set it when the consumer needs
# a specific type, e.g. kubernetes.io/dockerconfigjson.
type: Opaque
parametersSchema:
  openAPIV3Schema: CredentialsSecretData
```

**`types.go`** example:

```go
// definition/secrets/credentials/types.go
package credentials

// CredentialsSecretData describes the expected data keys for this secret type.
// +k8s:openapi-gen=true
type CredentialsSecretData struct {
    // Username is the database username.
    Username string `json:"username"`
    // Password is the database password.
    Password string `json:"password"`
}
```

**`ui.yaml`** example:

```yaml
# definition/secrets/credentials/ui.yaml
label: Database Credentials
componentsOrder:
  - username
  - password
components:
  username:
    uiType: text
    fieldParams:
      label: Username
      placeholder: Enter database username
    validation:
      required: true
  password:
    uiType: text
    fieldParams:
      label: Password
      placeholder: Enter database password
    validation:
      required: true
```

### Define ConfigMap Types

Use the `provider-sdk add configmap` command to scaffold a new configmap type:

```bash
# Add an application config type
provider-sdk add configmap --name app-config
```

This creates:
- `definition/configmaps/<name>/definition.yaml` — Schema configuration
- `definition/configmaps/<name>/ui.yaml` — UI rendering hints
- `definition/configmaps/<name>/types.go` — Go types for configmap data schema

#### ConfigMap Definition Structure

**`definition.yaml`** example:

```yaml
# definition/configmaps/app-config/definition.yaml
parametersSchema:
  openAPIV3Schema: AppConfigConfigMapData
```

**`types.go`** example:

```go
// definition/configmaps/app-config/types.go
package appconfig

// AppConfigConfigMapData describes the expected data keys for this configmap type.
// +k8s:openapi-gen=true
type AppConfigConfigMapData struct {
    // ConfigFile is the main configuration file content.
    ConfigFile string `json:"configFile"`
}
```

**`ui.yaml`** example:

```yaml
# definition/configmaps/app-config/ui.yaml
label: Application Configuration
componentsOrder:
  - configFile
components:
  configFile:
    uiType: text
    fieldParams:
      label: Configuration
      placeholder: |
        # Enter your configuration here
      multiline: true
      minRows: 5
      maxRows: 20
    validation:
      required: true
```

### Generated Output

When you run `make generate`, the secret and configmap definitions are included
in the Provider CR spec under `spec.secrets` and `spec.configMaps` respectively:

```yaml
# charts/<provider-name>/generated/provider-spec.yaml
spec:
  # ... other fields ...
  secrets:
    credentials:
      type: Opaque
      parametersSchema:
        openAPIV3Schema:
          properties:
            password:
              type: string
            username:
              type: string
          type: object
      uiSchema:
        components:
          password:
            fieldParams:
              label: Password
              placeholder: Enter database password
            uiType: text
            validation:
              required: true
          username:
            fieldParams:
              label: Username
              placeholder: Enter database username
            uiType: text
            validation:
              required: true
        componentsOrder:
          - username
          - password
        label: Database Credentials
  configMaps:
    app-config:
      parametersSchema:
        openAPIV3Schema:
          properties:
            configFile:
              type: string
          type: object
      uiSchema:
        components:
          configFile:
            fieldParams:
              label: Configuration
              maxRows: 20
              minRows: 5
              multiline: true
              placeholder: |
                # Enter your configuration here
            uiType: text
            validation:
              required: true
        componentsOrder:
          - configFile
        label: Application Configuration
```

---

## Provider SDK CLI Reference

### `provider-sdk init`

Scaffold a new provider project.

```bash
provider-sdk init \
  --name my-database \
  --module github.com/my-org/provider-my-database
```

### `provider-sdk add component`

Add a component to an existing provider project.

```bash
provider-sdk add component --name backupAgent --type backup
provider-sdk add component --name engine --type mongod --kind mongodb
```

Updates: `provider.yaml` (with `--kind`, also `componentTypes.<type>.kind`), `versions.yaml`,
`components/types.go`, `spec.go`

### `provider-sdk add topology`

Add a topology to an existing provider project.

```bash
provider-sdk add topology --name replicaSet
```

Creates: `topologies/<name>/topology.yaml`, `topologies/<name>/types.go`

### `provider-sdk add secret`

Add a secret type definition to an existing provider project.

```bash
provider-sdk add secret --name credentials
```

Creates: `secrets/<name>/definition.yaml`, `secrets/<name>/ui.yaml`, `secrets/<name>/types.go`

### `provider-sdk add configmap`

Add a configmap type definition to an existing provider project.

```bash
provider-sdk add configmap --name app-config
```

Creates: `configmaps/<name>/definition.yaml`, `configmaps/<name>/ui.yaml`, `configmaps/<name>/types.go`

### `provider-sdk generate`

Generate the Provider CR spec from definition/ files.

```bash
provider-sdk generate
```

Usually invoked via `go generate ./...` (see `gen.go`) or `make generate`.
It also stamps the chart with the OpenEverest the provider is built against
(see [Compatibility with OpenEverest](#compatibility-with-openeverest)), which
renders the chart; `--api-versions` adds API versions the cluster serves then
(see [Rendering the chart without a cluster](#rendering-the-chart-without-a-cluster)).

The generator also validates version bundles at build time — it ensures every
component name and version referenced in a bundle exists in `provider.yaml` and
the `componentTypes` catalog. An invalid bundle produces a fatal error rather
than silently emitting a broken Provider CR. It checks the provider's icon
the same way, failing on one that is not a square PNG or WebP of at most
16 KiB (see [Display name, description, vendor and icon](#display-name-description-vendor-and-icon)). It validates
`definition/monitoring.yaml` the same way, when present (see
[Declare monitoring support](#declare-monitoring-support)).

#### Parameter reference

```bash
provider-sdk generate --reference-doc docs/reference.md
```

`--reference-doc <path>` also writes a Markdown reference of every field users
can set: the versions and topologies, the whole `spec` of an Instance with your
`parameters` schemas in place, and the values of your BackupClasses, Secrets,
ConfigMaps and monitoring integrations. The Instance fields come from the CRD
of the `api/v2` module your `go.mod` requires.

The reference follows what the provider runtime accepts. A component's core
fields are those its topology lists in `supportedFields`, with the constraints
declared there (a topology that declares none accepts every field), and its
`type` is the declared one, the `enum` of `supportedFields.type`, or without an
enum every type in `componentTypes`. The parameters of `spec.monitoring.destinations[]`
come from the `instanceParametersSchema` of your monitoring integrations.

Descriptions are the Go doc comments of your types. Generation fails and lists
every field you define that has none; undocumented fields of the OpenEverest
API are only reported. Add the flag to the `go:generate` line in `gen.go`,
commit the file, and have your `verify` target check `docs/` for changes and
untracked files. Without the flag nothing changes.

### `provider-sdk verify`

Check that the chart is stamped with the OpenEverest the provider is built
against (see [Compatibility with OpenEverest](#compatibility-with-openeverest)),
that its `ClusterRole` allows what the provider needs to start (see
[Base RBAC](#base-rbac-pre-configured)), and that the provider release agrees
everywhere `generate` stamps it.

```bash
go tool provider-sdk verify [--chart-dir charts/<provider-name>] [--definition-dir definition] [--release] [--version X.Y.Z] [--api-versions <api-version>,...] [--image <image>]
```

The provider release is the `Chart.yaml` `appVersion`. `verify` fails unless
the Provider's `spec.release.version`, the `openeverest.io/provider-version` of
every BackupClass the chart renders, and that of every BackupClass in
`definition/backupclasses/zz_generated.backupclasses.yaml`, which the binary
embeds, carry it, and unless every class the chart renders is embedded. With
`--version`, the `appVersion` must also be that release.

`make verify` runs it; `build.yaml` and `release.yaml` run it on a tag with
`--release --version <tag>`. `--release` also fails when the provider is built
against an unreleased OpenEverest; `--version` fails when the tag was pushed
without a `make bump` commit (see [Cutting a Release](#cutting-a-release)).

`--api-versions` adds API versions the cluster serves when the chart is
rendered, as `generate`'s does (see
[Rendering the chart without a cluster](#rendering-the-chart-without-a-cluster)).

### `provider-sdk migrate`

Move a provider or integration built against OpenEverest up to v2.0.0-alpha.2 and
provider-sdk v0 onto the OpenEverest modules and the v1 API versions (see
[Migrating](#migrating-from-provider-sdk-v0--openeverest-v200-alphax)).

```bash
go get -tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk@<version>
go tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk migrate [--version <version>] [--module-version <module>@<version>]... [--tidy] [--dir .]
```

---

## Migrating from provider-sdk v0 / OpenEverest v2.0.0-alpha.x

Up to v2.0.0-alpha.2, a provider required one module for everything,
`github.com/openeverest/openeverest/v2`, and ran provider-sdk from
`github.com/openeverest/provider-sdk` (v0). OpenEverest then split its repository into
modules, released together at the same version:

| Was (`github.com/openeverest/openeverest/v2/...`) | Is now |
|---|---|
| `api/<group>/v1alpha1` | `github.com/openeverest/openeverest/api/v2/<group>/v1` (package `v1`; the groups serve `v1` only) |
| `contract/...` | `github.com/openeverest/openeverest/api/v2/contract/...` |
| `config/crd/bases` (package `bases`) | `github.com/openeverest/openeverest/api/v2/crds` (package `crds`) |
| `provider-runtime/...` | `github.com/openeverest/openeverest/provider-runtime/v2/...` |
| `backupstorageclasses/...` | `github.com/openeverest/openeverest/backupstorageclasses/v2/...` |
| `client` | `github.com/openeverest/openeverest/client/v2` |
| `pkg/common.OpenEverestDefinitionLabel`, `BackupImportNameLabel` | `contract.DefinitionLabel`, `contract.BackupImportNameLabel` |
| `pkg/...`, `commands/...` | internal to core: copy what you use |
| tool `github.com/openeverest/provider-sdk` | tool `github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk` |
| tool `.../v2/pkg/classgen/cmd/classgen` | tool `github.com/openeverest/openeverest/provider-sdk/v2/cmd/classgen` |

provider-runtime also dropped two helpers: `(*controller.Context).BackupStorageS3` and
`controller.NewS3Client`. A provider reads a storage with `c.BackupStorageSettings(bs)` (or
`controller.ReadBackupStorage` outside a reconcile), decodes it with `s3.DecodeStorage` of
`backupstorageclasses/v2/s3`, and builds an S3 client with `client.New` of
`backupstorageclasses/v2/s3/client` and `controller.BackupStorageTLSConfig`.

`provider-sdk migrate` does all of this. Run it at the root of the module, with the
provider-sdk of the release to move to, as a tool of the module. Name it by its full
path: the provider-sdk v0 tool of the module is called `provider-sdk` too, until the
migration rewrites it.

```bash
go get -tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk@<version>
go tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk migrate --tidy
go build ./... && go test ./...
make generate   # restamps the chart with the contract version of the new core
```

A release of OpenEverest tags `provider-sdk/v2` with `provider-runtime/v2`, and
`backupstorageclasses/v2`, at its version only when one of them changed; otherwise
they keep their previous tag. For such a release, install the provider-sdk of that
tag, and pass the release as `--version` and each kept module as `--module-version`:

```bash
go tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk migrate --tidy \
  --version v2.1.0 \
  --module-version github.com/openeverest/openeverest/provider-sdk/v2@v2.1.0-rc.2 \
  --module-version github.com/openeverest/openeverest/provider-runtime/v2@v2.1.0-rc.2
```

It:

- rewrites the imports of every Go file of the module (not `vendor/`, `testdata/`, or
  directories starting with `_` or `.`; a nested module is migrated on its own), keeping the
  name the code uses when the package name changed (`bases`);
- rewrites the two labels of `pkg/common` to the contract package;
- rewrites `c.BackupStorageS3(bs)` to `openeverestcompat.BackupStorageS3(c, bs)` and
  `controller.NewS3Client(...)` to `openeverestcompat.NewS3Client(...)`, and writes those two
  functions into `internal/openeverestcompat/`, on top of the APIs above. The package is
  yours: inline it when you like;
- rewrites `//go:generate` directives that run the old commands;
- updates `go.mod`: drops the old modules, requires the new modules the code uses at
  `--version` (by default, the version the provider-sdk binary is released with; a local build
  needs the flag), never lowering one, rewrites the `tool` directives, and turns a `replace`
  of core by a checkout into a `replace` of each new module by its directory;
- moves the module onto the `v1` API versions, which replaced `v1alpha1` in place (the
  migration `openeverest-v1-apis`):
  - an import of an API package named after `v1alpha1` (`corev1alpha1`, `backupv1alpha1`,
    or `v1alpha1` itself) takes the name core uses: `oecorev1`, `backupv1`, `monitoringv1`,
    `commonv1`, `extensionsv1`, or a variant when the file already uses that name, never
    `corev1`;
  - `<group>.openeverest.io/v1alpha1`, for the four OpenEverest groups only, becomes
    `<group>.openeverest.io/v1` in Go strings and comments and in manifests, charts,
    chainsaw tests, scripts and docs. A group of your own below `openeverest.io` stays;
  - with the types of the module, which it loads after `go mod tidy` (so pass `--tidy`, or
    run it again after tidying), it rewrites the fields the API review renamed:
    `Service.ServiceType` is `Type`, `LoadBalancerService.SourceRanges` is
    `Service.LoadBalancerSourceRanges`, the operations' `LastObservedGeneration` is
    `ObservedGeneration`, the bools that became enums (`ConnectionTLS.Required`,
    `BackupClassSpec.SupportsImport`, `ProviderManagedSpec.SupportsPITR`,
    `PluginSpec.Enabled`) and presence structs (`SourceRequirements.Metrics`,
    `Connection`, `Logs`), and the verdict types that moved to `common`. A
    `ConnectionTLS.Required` set at run time becomes
    `openeverestcompat.ConnectionTLSMode(...)`, which it writes into
    `internal/openeverestcompat/tls.go`. What it can't convert, such as a read of
    `ComponentVersion.Deprecated` or `BackupStatus.Size`, now a `resource.Quantity`, it
    reports with the replacement. It writes a string literal of the retention and recovery
    target enums in PascalCase (`"latest"` becomes `"Latest"`), and once it has rewritten
    the files it loads them again and reports what still fails to build, so that it never
    reports nothing to fix when the build fails;
  - in the YAML of OpenEverest objects, in the Instance specs of chart values and in
    `definition/versions.yaml`, it renames the same fields (`serviceType`,
    `loadBalancerService.sourceRanges`, `lastObservedGeneration`, `supportsImport`,
    `supportsPITR`, a Plugin's `enabled`, `tls.required`, a version's `deprecated`, which is
    `stage: Deprecated`), writes a MonitoringClass's `requires` as objects (`metrics: {}`),
    and writes the retention and recovery target enums in PascalCase (`Count`, `Latest`). It
    also renames them in the field paths of UI schemas and conformance tests. What it can't
    rewrite, and the API server would reject, it reports to fix by hand: a value it can't
    read (a Helm template), a value the v1 enum doesn't have, a Backup's `status.size` that
    isn't a quantity, a field the v1 API removed (a Plugin's `cli` and
    `backend.credentialsSecretRef`, a BackupClass's `instanceConstraints`) and a kind the
    v1 group doesn't serve, such as `InstalledExtension`. It leaves the properties of JSON
    schemas alone;
- rewrites the lines every scaffolded repository shares: the CRD lookups in Makefiles,
  scripts and workflows read `crds` of `github.com/openeverest/openeverest/api/v2`, a version
  read from `go.mod` reads the api module's, and gci's prefix in `.golangci.yml` becomes
  `github.com/openeverest/openeverest`;
- records the migrations in `.provider-sdk.yaml`, so a second run reports nothing to do.

One change is yours to make before `make generate`: a provider with topologies must set
`defaultTopology` in `definition/provider.yaml`, also when it has a single one, or `generate`
fails. Set it to the topology your `Sync` falls back to when an Instance names none; `migrate`
can't tell which one that is. See [Default topology](#default-topology).

It does not run `go mod tidy` unless you pass `--tidy`, and then only when nothing is left to
fix by hand: with an import of a core package left, tidy would require
`github.com/openeverest/openeverest/v2` again. What it cannot migrate it reports with the
file and line and the error the build gives, for example
`no required module provides package github.com/openeverest/openeverest/v2/pkg/kubernetes`.
It also lists the strings of Go files, and the lines of Makefiles, scripts and workflows,
that still name the old modules, such as a test that runs `go list -m` on core to read the
CRDs from `config/crd/bases`: read `crds.CRDs` of the api module's `crds` package instead. It
lists the `//go:generate` and `go run` lines of a nested module that run an old command,
such as an `api` module that runs classgen with `go run`: run `migrate` there too. And it
lists the legacy names `api/v2/contract` publishes (the finalizers and labels of releases
before OpenEverest 2) where the module still writes one; it never rewrites them, since
recognising what an older release left behind is their one use.

Changes in behaviour that no rename covers are yours: the provider runtime no longer takes
over an object an Instance doesn't control (`Context.ApplyShared`, and
`controller.WithoutOwner` for an object the Instance manages but must not own, see [Objects
the Instance must not own](#objects-the-instance-must-not-own)), and enum values that reach
an error message, such as a retention type, are PascalCase. The entries of
`api/contract/CHANGES` list every change for extensions. `migrate` works on one Go module:
the charts of a plugin whose Go backend is a module of its own, in a subdirectory, are yours
to move.

A dependency that still requires `github.com/openeverest/openeverest/v2` blocks the
migration: the build links its API types beside those of the api module. Where the two meet,
the compiler reports `cannot use x (variable of type *".../api/v2/core/v1".Instance) as
*".../v2/api/core/v1alpha1".Instance value`, and what the dependency reads and writes is
`core.openeverest.io/v1alpha1`, which OpenEverest no longer serves. `migrate` lists such
dependencies from `go mod graph`. Bump each to a release built on the new modules, or migrate it first.

A scaffold now also keeps its development tools in `tools/go.mod`
(see [Code Generation](#code-generation)). `migrate` leaves the tools of an existing
`go.mod` other than provider-sdk and classgen as they are; to move them, copy `tools/` and the
Makefile's `TOOL` variables from a fresh `provider-sdk init`, then `go get -tool <tool>@none`
in the main module.

---

## Checklist: What You Need for a Working Provider

Use this checklist to track your progress:

- [ ] **Components defined** in `definition/provider.yaml`
- [ ] **Version catalog** filled in `definition/versions.yaml`
- [ ] **Version bundles** defined in `definition/versions.yaml` with the default named by `defaultVersion`
- [ ] **At least one topology** in `definition/topologies/`
- [ ] **UI schema** configured in each topology's `topology.yaml`
- [ ] **Provider interface** implemented in `internal/provider/provider.go`:
  - [ ] `Validate()` — validates Instance spec
  - [ ] `Sync()` — creates/updates operator resources
  - [ ] `Status()` — reports facts: converged, available, problems, operations, connection details, desired replicas
  - [ ] `Cleanup()` — handles deletion
- [ ] **Pod labels** from `c.PodLabels` on every component's pods, with `list` and `watch` on pods
- [ ] **Operator scheme** registered in `SchemeFuncs`
- [ ] **Watch configs** set for operator resources
- [ ] **RBAC markers** added for all operator resources
- [ ] **Component constants** in `internal/common/spec.go`
- [ ] **Custom types** (if needed) in `definition/components/types.go`
- [ ] **Topology config types** (if needed) in `definition/topologies/*/types.go`
- [ ] **`make generate`** runs without errors
- [ ] **Integration tests** pass
- [ ] **Presets** defined in `charts/<provider-name>/values.yaml` (optional, but recommended)
- [ ] **Secret types** defined in `definition/secrets/` (optional)
- [ ] **ConfigMap types** defined in `definition/configmaps/` (optional)
- [ ] **Monitoring contract** declared in `definition/monitoring.yaml` and [implemented](#implement-it) (optional)
