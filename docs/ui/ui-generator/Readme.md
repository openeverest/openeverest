# UI Generator

Last updated: 2026-12-03

## Table of Contents

- [What is UI Generator?](#what-is-ui-generator)
- [How Does It Work?](#how-does-it-work)
- [Top-Level Structure](#top-level-structure)
  - [Topology](#topology)
  - [Sections](#sections)
  - [Components](#components)
  - [Component vs ComponentGroup](#component-vs-componentgroup)
    - [Component (Single Field)](#component-single-field)
    - [ComponentGroup (Nested Fields)](#componentgroup-nested-fields)
    - [Widget (Host-Rendered Component)](#widget-host-rendered-component)
- [Mode-Aware Overrides](#mode-aware-overrides)
  - [Component-level modes](#component-level-modes)
  - [FieldParams-level modes](#fieldparams-level-modes)
  - [Group-level modes](#group-level-modes)
  - [Validation-level modes](#validation-level-modes)
- Field Types
  - [List Field](components/list-field.md) (Tech Preview)
  - [Map Field](components/map-field.md) (Tech Preview)
  - [Number Field](components/number-field.md)
  - [Quantity Field](components/quantity-field.md)
  - [Secret Field](components/secret-field.md)
  - [Select Field](components/select-field.md)
  - [Text Field](components/text-field.md)
  - [Toggle Field](components/toggle-field.md)
- [Groups](groups.md)
  - [Line Group](groups.md#line-group)
  - [Accordion Group](groups.md#accordion-group)
  - [Bordered Group](groups.md#bordered-group)
  - [Toggleable Group](groups.md#toggleable-group)
- [Widgets](widgets.md)
  - [Pod Scheduling Policy](widgets.md#pod-scheduling-policy)
- [Validation](validation.md)
  - [Default Validation](validation.md#default-validation)
  - [Schema Custom Validation](validation.md#schema-custom-validation)
  - [Common Validation Rules](validation.md#common-validation-rules)
    - [Required Field Validation](validation.md#required)
    - [Regex Validation](validation.md#regex)
  - [CEL Expression Validation](validation.md#cel-expression-validation)
  - [Mode-Aware Validation](validation.md#mode-aware-validation)
- [Advanced Properties](#advanced-properties)
  - [Path vs ID](#path-vs-id)
  - [Components Order](#components-order)
  - [CEL Condition Rendering](#cel-condition-rendering)
  - [API Providers](api-providers.md)
- [Complete Example](#complete-example)
- [Known Limitations](known-limitations.md)

## What is UI Generator?

`ui-generator` is a utility for dynamically generating UI forms based on JSON schema definitions. It allows developers to create complex multi-step forms without writing repetitive UI code.

## How Does It Work?

- You define your form structure using a JSON schema.
- Each field in the schema specifies its type, path, and parameters.
- The generator builds the form and handles default values, validation, and grouping automatically.

//TODO To simplify the work on creating a schema, you can use the ui-generator-builder + section that describes the builder.

## Top-Level Structure

The schema is organized by **topologies** - different form configurations for different use cases. Each topology defines its own set of sections and their order.

```yaml
replica:
  sections: { ... }
  sectionsOrder:
    - basicInfo
    - resources
sharded:
  sections: { ... }
  sectionsOrder:
    - basicInfo
    - resources
```

### Topology

A **topology** is a top-level key representing a specific form configuration. Each topology contains:

- **`sections`**: An object where each key is a section containing form components
- **`sectionsOrder`** (optional): An array defining the order in which sections should be displayed

Only the selected topology's fields are submitted. When the user switches topology, values bound only
by the previous topology's paths (for example `spec.components.configServer` after switching from
`sharded` to `replica`) are dropped, so each topology must declare every path it needs — including
ones it shares with another topology.

example for psmdb operator:

```yaml
replica:
  sections:
    basicInfo: { ... }
    resources: { ... }
  sectionsOrder:
    - basicInfo
    - resources
```

### Sections

**Sections** are logical groupings of form fields, typically representing steps in a multi-step form. These sections also describe exactly how the data will be arranged on the db overview page. Each section can have:

- **`label`** (optional): Display name for the section
- **`description`** (optional): Description text for the section
- **`components`**: An object containing Component or ComponentGroup definitions
- **`componentsOrder`** (optional): An array specifying the order of components

Example:

```yaml
basicInfo:
  label: Basic Information
  description: Provide the basic information for your new database.
  components:
    version: { ... }
    nodes: { ... }
  componentsOrder:
    - version
    - nodes
```

//TODO if you don't want to use multiSteps you can put everything what you need into the one form

### Components

**Components** are the building blocks of the form. The `components` object contains key-value pairs where:

- **Key**: A unique identifier for the component (used for internal references)
- **Value**: Either a single field or a group of nested fields or groups.

Keys starting with `_` (e.g. `_row`, `_toggleable`, `_disabled`) are reserved for the engine, which derives
them while reading the schema. A component that sets one has it ignored, and
`provider-sdk generate` rejects the schema (rule `reserved-key`).

### Component vs ComponentGroup

#### Component (Single Field)

A **Component** represents a single form field with the following properties:

- **`uiType`**: Type of UI control (`'number'`, `'select'`, `'hidden'`), or `'widget'` for a host-rendered component (see [Widget](#widget-host-rendered-component))
- **`path`** OR **`id`**: The data path in the resulting form values (e.g., `"spec.replica.nodes"`). For widgets, defined by each widget type.
- **`fieldParams`**: Configuration for the field (label, placeholder, defaultValue, etc.). Supports `modes` for documented per-mode overrides of shared field params
- **`modes`** (optional): Per-mode component-level overrides (e.g. `uiType: hidden`)
- **`validation`** (optional): Validation rules (min, max, etc.). Supports `modes` for per-mode overrides
- **`techPreview`** (optional): Flag to indicate if the field is in technical preview

Example:

```yaml
numberOfnodes:
  uiType: number
  path: spec.replica.nodes
  fieldParams:
    label: Number of nodes
    defaultValue: 3
  validation:
    min: 1
    max: 7
```

#### ComponentGroup (Nested Fields)

A **ComponentGroup** allows you to group multiple components together with custom layout:

- **`uiType`**: Must be `'group'` or `'hidden'`

//TODO If the uiType is hidden, the component will not be displayed on the UI and, as a result, will not participate in generating data for the api.

- **`groupType`** (optional). For a detailed description of the type of groups and their use, see [Groups](groups.md).
- **`label`** (optional): Display label for the group.
- **`description`** (optional): Description text for the group
- **`modes`** (optional): Per-mode group overrides (`hidden` / `disabled` / `description`). See [Group-level modes](#group-level-modes).

The label and description display format may look different for different groups. A detailed description can be found in [Groups](groups.md).

- **`components`**: Nested components (can include other groups)
- **`componentsOrder`** (optional): Order of nested components
- **`groupParams`** (optional): Reserved for group-specific settings; no group type reads it yet, so it currently has no effect.

Example:

```yaml
resources:
  uiType: group
  groupType: line
  label: Resources
  components:
    cpu:
      uiType: number
      path: spec.resources.cpu
      fieldParams:
        label: CPU
        defaultValue: 1
    memory:
      uiType: number
      path: spec.resources.memory
      fieldParams:
        label: Memory (GB)
        defaultValue: 2
  componentsOrder:
    - cpu
    - memory
```

#### Widget (Host-Rendered Component)

A **Widget** is a component the application renders itself (`uiType: widget` + `widgetType`),
for UI that plain fields can't describe. See [Widgets](widgets.md) for the supported widget types.

## Mode-Aware Overrides

The form runs in one of four modes:

| Mode      | When                                                             |
| --------- | ---------------------------------------------------------------- |
| `new`     | Creating a database                                              |
| `edit`    | Changing an existing database                                    |
| `restore` | Creating a database from a backup of another database            |
| `import`  | Creating a database from a backup imported from a backup storage |

### Component-level modes

Use a component's `modes` to hide it in a mode with `uiType: hidden`. A hidden field isn't
rendered or validated in that mode, and in `restore` it doesn't take the source instance's value.

```yaml
userSecret:
  uiType: secret
  path: spec.userSecretRef.name
  fieldParams:
    label: Database users
    definition: user
  modes:
    restore:
      uiType: hidden
```

### FieldParams-level modes

Use `fieldParams.modes` when the override belongs to the field presentation layer.

For now, the documented and supported `fieldParams.modes` overrides are:

- `disabled`
- `readOnly`
- `label`
- `helperText`
- `defaultValue`
- `autoFocus`

A [map field](components/map-field.md#locking-rows) and a
[list field](components/list-field.md#locking-rows) also take `disableAdd` and `disableRemove`.

```yaml
dbName:
  uiType: text
  path: metadata.name
  fieldParams:
    label: Database name
    helperText: Must be unique
    modes:
      edit:
        disabled: true
        helperText: Name cannot be changed after creation
```

### Group-level modes

Use a group's `modes` to hide or lock a whole section per form mode — without repeating the
flag on every child. Applies to every group (no `groupType`, `line`, `bordered`, `accordion`,
`toggleable`). A [map field](components/map-field.md)'s `itemTemplate` is not one of those
groups: `modes` there are ignored. Hide or disable the map field itself.

| Flag          | Effect                                                                                                                                                           |
| ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hidden`      | Group and descendants are **not rendered** and **not validated**. Existing instance values are **passthrough** (kept as-is on submit and still present in form data). |
| `disabled`    | Group renders **read-only**; `disabled` **cascades** to every descendant field, widget, and the toggleable switch. Children cannot re-enable.                    |
| `description` | Replaces the group's static `description` in that mode (e.g. to explain why a disabled group is locked). Shown on every group (no `groupType`, `line`, `bordered`, `accordion`, `toggleable`). |

**`hidden` keeps data on purpose.** It is a FormMode visibility switch (e.g. "don't show Monitoring
during restore"), not a value-driven if/else branch. Values under the group stay in the form and on
submit so an existing instance is not wiped when the section is off-screen. CEL rules on fields
*inside* the hidden group are not collected; rules *outside* that read those paths still see the
stored values. This is **not** the same as:

- turning a `toggleable` group **off** — that **removes** its paths from the payload and from CEL's
  active context; or
- **CEL conditional rendering** (show group A or group B from a controlling field) — that is a
  separate, not-yet-implemented feature. Do not use `modes.hidden` for that; stale branch state would
  remain on submit.

To explain a `disabled` lock at group level, set `modes.<mode>.description` (preferred) rather than
repeating `fieldParams.modes.<mode>.helperText` on every child.

```yaml
monitoring:
  uiType: group
  groupType: bordered
  label: Monitoring
  modes:
    restore: { hidden: true } # section + children not shown in restore; values kept
    edit:
      disabled: true # section shown but read-only (children disabled)
      description: Can't be changed after creation
  components:
    endpoint:
      uiType: select
      path: spec.monitoring.monitoringConfigName
    interval:
      uiType: number
      path: spec.monitoring.scrapeIntervalSeconds
  componentsOrder: [endpoint, interval]
```

Only `new`, `edit`, `restore` and `import` are form modes. A mode entry may set `hidden` / `disabled`
(booleans) and `description` (string). The UI treats any other truthy value for the booleans (such as
the text `"false"`) as true. Each mode takes a map of flags: `restore: true` is not
`restore: { hidden: true }`. A mode that isn't a form mode (`restor`), a flag that isn't read
(`readOnly`), a flag of the wrong type, or a `modes` or mode that isn't a map is reported by
`provider-sdk generate` (`group-modes-unknown-mode`, `group-modes-unknown-flag`,
`group-modes-invalid-flag`, `group-modes-not-a-map`) and, in development builds, by a console warning.

### Validation-level modes

Use `validation.modes` when the override belongs to validation logic.
Validation-specific mode-aware behavior is documented in [validation.md](validation.md#mode-aware-validation).

## Advanced Properties

### Path vs ID

Each field component must have either a `path` or an `id` property (but not both).
For [widgets](widgets.md), where the data lives is defined by each widget type.

- **`path`**: Dot-notation string representing where the value should be stored in the form data
  - Example: `"spec.replica.nodes"` → `{ spec: { replica: { nodes: value } } }`
  - **Use relative field names — never absolute paths, and never array segments (`[]`).**
    See [Path scoping](#path-scoping).
  - It may be an array of dot-notation paths for one control that writes the same value to
    multiple API targets. The first path is the registered form field; server-side runtime
    errors on any target are routed back to that one control.
- **`id`**: Custom identifier used when you don’t want to include field data in the final API request, but need it for validation or conditional rendering.

### Path scoping

A component's `path` is its write target, **relative to the section's root** — the object the
schema describes. Spell the real sub-structure below that root, so the schema alone says where the
value lands. The host supplies the root (the form field is `<root>.<path>`) and never injects keys
between the root and the path.

| Schema                                    | Root                                        | Example `path`                      |
| ----------------------------------------- | ------------------------------------------- | ----------------------------------- |
| Topology                                  | the Instance                                | `spec.components.engine.replicas`   |
| Backup class `pitr`                       | one storage's `pitr`                        | `parameters.timeBetweenUploads`     |
| Secret definition                         | the secret's data                           | `MONGODB_USER`                      |
| Monitoring class `destination`            | the MonitoringDestination's `spec`          | `parameters.url`                    |
| Monitoring class `credentials.<authMode>` | the credentials Secret's data               | `token`                             |
| Monitoring class `instance`               | one entry of `spec.monitoring.destinations` | `parameters.resources.requests.cpu` |

A monitoring class without a `destination` form gets text and key/value fields generated from the
string and string-map properties of its `destinationParametersSchema`; without a
`credentials.<authMode>` form, it gets one masked input per credential key the auth mode declares.
Settings shows a destination's address only when the `destination` form writes `parameters.url`.

- ❌ `path: spec.backup.storages[].pitr.parameters.timeBetweenUploads`

No absolute paths and no array segments (`[]`): an empty `[]` has no index to bind to, and
an absolute path hard-codes the resource shape so the section can't be reused elsewhere.
To edit a map, use a [map field](components/map-field.md); to edit a list of strings or numbers, a
[list field](components/list-field.md). Binding into an array, e.g. to one field of a list of
objects, is not supported yet — see [Known Limitations](known-limitations.md#maps-and-lists).

### Components Order

Both sections and groups can specify the order of their child elements using the `Order` suffix:

- **`sectionsOrder`**: Array of section keys defining section order
- **`componentsOrder`**: Array of component keys defining component order within a section or group

If not specified, the order is determined by the object key insertion order. If only a few sections are ordered, they will be ordered and displayed first. The remaining sections/components will be displayed next by the object key insertion order.

**Example:**

```yaml
sections:
  basicInfo: { ... }
  resources: { ... }
  advanced: { ... }
sectionsOrder:
  - basicInfo
  - resources
  - advanced
```

The next is also valid:

```yaml
sectionsOrder:
  - resources
  - advanced
```

### CEL Condition Rendering

//TODO

## Complete Example

//TODO update after release of psbdb-provider

```yaml
uiSchema:
  replicaSet:
    sections:
      databaseVersion:
        label: "Database Version"
        description: "Provide the information about the database version you want to use."
        components:
          version:
            uiType: select
            path: "spec.engine.version"
            fieldParams:
              label: "Database Version"
              optionsPath: "spec.componentTypes.mongod.versions"
              optionsPathConfig:
                labelPath: "version"
                valuePath: "version"
                defaultValuePath: "spec.componentTypes.mongod.defaultVersion"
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
                      step: 0.1
                    validation:
                      min: 0.6
                      required: true

                  memory:
                    path: "spec.components.engine.resources.limits.memory"
                    uiType: number
                    fieldParams:
                      label: "Memory"
                      defaultValue: 4
                      step: 0.001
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
      advanced:
        label: "Advanced configuration"
        description: "Configure advanced settings for your database"
        components:
          storageClass:
            uiType: select
            path: spec.components.engine.storage.storageClass
            fieldParams:
              label: "Storage class"
              defaultValue: "local-path"
              options:
                - label: "local-path"
                  value: "local-path"
          configuration:
            uiType: text
            path: spec.components.engine.configuration
            fieldParams:
              label: "Advanced configuration"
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
  sharded:
    sections:
      databaseVersion:
        label: "Database Version"
        description: "Provide the information about the database version you want to use."
        components:
          version:
            uiType: select
            path: "spec.engine.version"
            fieldParams:
              label: "Database Version"
              optionsPath: "spec.componentTypes.mongod.versions"
              optionsPathConfig:
                labelPath: "version"
                valuePath: "version"
                defaultValuePath: "spec.componentTypes.mongod.defaultVersion"
            validation:
              required: true
      resources:
        label: "Resources"
        description: "Some description about resources"
        components:
          shards:
            uiType: number
            path: "spec.sharding.shards"
            fieldParams:
              label: "Nº of shards"
              defaultValue: 1
            validation:
              required: true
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
          nodesResources:
            uiType: group
            groupType: line
            components:
              cpu:
                path: "spec.components.engine.resources.limits.cpu"
                uiType: number
                fieldParams:
                  label: "CPU"
                  defaultValue: 1
                  step: 0.1
                validation:
                  min: 0.6
                  required: true
              memory:
                path: "spec.components.engine.resources.limits.memory"
                uiType: number
                fieldParams:
                  label: "Memory"
                  defaultValue: 4
                  step: 0.001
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
          numberOfRouters:
            path: "spec.components.proxy.replicas"
            uiType: number
            fieldParams:
              label: "Number of routers"
          routersResources:
            uiType: group
            groupType: line
            components:
              cpu:
                path: "spec.components.proxy.resources.limits.cpu"
                uiType: number
                fieldParams:
                  label: "CPU"
                validation:
                  min: 1
                  max: 10
              memory:
                path: "spec.components.proxy.resources.limits.memory"
                uiType: number
                fieldParams:
                  label: "Memory"
                validation:
                  min: 1
                  max: 10
          numberOfConfigServers:
            uiType: number
            path: "spec.components.configServer.replicas"
            fieldParams:
              label: "Nº of configuration servers"
              defaultValue: 3
            validation:
              celExpressions:
                - celExpr: "!(spec.components.engine.replicas > 1 && spec.components.configServer.replicas == 1)"
                  message: "The number of configuration servers cannot be 1 if the number of database nodes is greater than 1"
        componentsOrder:
          - shards
          - numberOfnodes
          - nodesResources
          - numberOfRouters
          - routersResources
          - numberOfConfigServers
      advanced:
        label: "Advanced configuration"
        description: "Configure advanced settings for your database"
        components:
          storageClass:
            uiType: select
            path: spec.components.engine.storage.storageClass
            fieldParams:
              label: "Storage class"
              defaultValue: "local-path"
              options:
                - label: "local-path"
                  value: "local-path"
          configuration:
            uiType: text
            path: spec.components.engine.configuration
            fieldParams:
              label: "Advanced configuration"
              defaultValue: "operationProfiling:\n  mode: slowOp\n"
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

## Metadata

- Owner: UI
- Status: current
- Last updated: 2026-12-17
