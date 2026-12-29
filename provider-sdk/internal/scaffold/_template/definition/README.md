# Provider Definition

This directory contains all the files you edit when creating or maintaining an
OpenEverest provider. Everything related to the provider's **identity**,
**versions**, **topologies**, **UI**, and **custom schemas** lives here.

> **For a complete development guide, see [PROVIDER_DEVELOPMENT.md](github.com/openeverest/openeverest/blob/main/provider-sdk/PROVIDER_DEVELOPMENT.md).**

## Directory Layout

```
definition/
├── provider.yaml                    # Provider name and identity, component→type mapping, type kinds
├── versions.yaml                    # Component types and their version/image catalog
├── monitoring.yaml                  # Monitoring contract (optional)
├── types.go                         # Shared types (e.g. TopologyType)
├── components/
│   └── types.go                     # Component custom spec types
└── topologies/
    └── [[ .TopologyName ]]/
        ├── topology.yaml            # Topology config + UI schema (co-located)
        └── types.go                 # Topology-specific config types
```

## Quick Reference

| File | Purpose | When to edit |
|------|---------|--------------|
| `provider.yaml` | Names the provider and says how OpenEverest shows it (display name, description, vendor, icon), maps logical component names to types and declares each type's kind (e.g. `mongod: {kind: mongodb}`). | When adding/removing a component, declaring a kind or changing how the provider is shown. |
| `versions.yaml` | Lists available versions and container images per component type. | When adding operator releases. |
| `monitoring.yaml` | Declares the monitoring integrations the provider renders and what each component type exposes. Optional; ships commented out. | When adding monitoring support to a component type. |
| `types.go` | Shared Go types used across the provider. | When adding provider-wide types. |
| `components/types.go` | Go structs for component custom specs. | When a component needs custom config. |
| `topologies/<name>/topology.yaml` | Defines a deployment topology and its UI rendering. | When adding a topology or changing its UI. |
| `topologies/<name>/types.go` | Go struct for topology-specific custom config. | When a topology needs custom config fields. |

## Adding Components and Topologies

Use the provider-sdk CLI to add components and topologies:

```bash
# Add a new component
provider-sdk add component --name backupAgent --type backup

# Add a new topology
provider-sdk add topology --name replicaSet
```

## How It All Fits Together

```
definition/ files
       │
       ▼
provider-sdk generate  ──▶  charts/<name>/generated/provider-spec.yaml
       │
       ▼
Helm chart template    ──▶  .Files.Get "generated/provider-spec.yaml"
```

Run `make generate` to regenerate all generated files.
