# UI Generator — Schema Reference (props tree)

> Schema props are defined in `ui-generator.types.ts`.
> **Legend:** no marker means implemented; `🛠️` means planned / not implemented yet. In flowcharts, non-implemented nodes also use a dashed border.

Read the diagrams top-down: topology → sections → components (leaf fields) / groups (containers) → their params.

## Overview Map

```mermaid
flowchart TD
  T["TopologyUISchemas"] --> TP["Topology<br/>(by topology name)"]
  TP --> SO["sectionsOrder?"]
  TP --> S["sections"]
  S --> SEC["Section<br/>(by section name)"]
  SEC --> SM["label? / description?"]
  SEC --> CO["componentsOrder?"]
  SEC --> C["components"]
  C --> CMP["Component<br/>(leaf field)"]
  C --> WGT["Widget<br/>(uiType: widget)"]
  C --> GRP["ComponentGroup<br/>(container)"]
  GRP --> C

  CMP --> FP["fieldParams"]
  CMP --> VAL["validation?"]
  CMP --> PID["path | id"]
  CMP --> DS["dataSource?"]
  CMP --> MOD["modes?"]
```

## Level 2 — ComponentGroup (container)

```mermaid
flowchart TD
  G["ComponentGroup"] --> U["uiType<br/>(group, hidden)"]
  G --> LD["label? / description?"]
  G --> GT["groupType?<br/>(accordion, line, bordered, toggleable, collapsible🛠️)"]
  G --> GP["groupParams?<br/>(Record&lt;string, unknown&gt;, GroupParams🛠️)"]
  G --> MOD["modes?<br/>(hidden / disabled / description per FormMode)"]
  G --> CH["components / componentsOrder?"]
  CH --> GATE["child toggle: gate? 🛠️"]

  classDef planned stroke-dasharray:5 4,stroke:#6c8ebf,stroke-width:1.5px;
  class GATE planned;
```

- **`modes?`** — `{ [FormMode]: { hidden?, disabled?, description? } }`. `hidden` drops the group
  from render and validation (instance values stay passthrough in form data / submit — intentional;
  not a value-driven absent branch). `disabled` makes the group read-only and cascades `disabled`
  to every descendant field (and the toggleable switch), marking the group `_disabled`.
  `description` replaces the group's static description in that mode and is rendered by every
  group wrapper. Orthogonal to `groupType`.
- `gate` 🛠️ is a flag on a child `toggle` (part of the group-kernel proposal, tracked separately).

## Level 2 — Component (leaf field)

```mermaid
flowchart TD
  CMP["Component"] --> UT["uiType<br/>(number, quantity, select, text, toggle, secret, map, hidden)"]
  CMP --> PID{"path | id"}
  CMP --> TP2["techPreview? 🛠️"]
  CMP --> DS2["dataSource?"]
  DS2 --> PROVIDER["provider<br/>(storageClasses)"]
  CMP --> MOD2["modes?"]
  MOD2 --> FORM_MODE["FormMode<br/>(new, edit, restore, import)"]
  CMP --> FP2["fieldParams"]
  CMP --> VAL2["validation?"]

  classDef planned stroke-dasharray:5 4,stroke:#6c8ebf,stroke-width:1.5px;
  class TP2 planned;
```

- **`path` | `id`** — `path` (`string` | `string[]`) writes to the API; an array is a multi-path (`[0]` is the source, all entries are targets). `id` has no API binding and is used only for validation / CEL.
- **`dataSource.provider`** — a key in the open runtime registry (`register()`), not a closed enum.
- **`modes?`** — `{ [FormMode]: { uiType? } }`; the create wizard runs in `import` when it creates a database from an imported backup.

## Level 2 — Map (repeatable leaf, Tech Preview)

```mermaid
flowchart TD
  M["Map"] --> MU["uiType: map"]
  M --> MP["path<br/>(one)"]
  M --> MI["itemTemplate"]
  MI --> MIU["uiType: group<br/>groupType: line | none"]
  MI --> MIC["components"]
  MIC --> MIK["text field, path: key"]
  MIC --> MIVA["text field, path: value"]
  M --> MR["_row<br/>(set by preprocess)"]
```

- **The data shape is the `uiType`** — `map` writes `{ key: value }`; `list` is planned in
  [#1959](https://github.com/openeverest/openeverest/issues/1959).
- **One field, one `path`** — the map writes its whole value to `path`; paths inside a row are the
  row's own (`key`, `value`), never schema paths. A map with several paths is dropped: an edit reads
  only the first.
- **`itemTemplate`** describes one row, written as a group like anywhere else: a mini-section
  whose fields' paths are relative to the row. The container decides what is written: `map` takes
  rows of a field at `key` and a field at `value` and writes an object. Today both are text fields,
  in a `line` group or stacked; a typed value, more fields and nested groups are planned (🛠️). The
  fields are told apart by `path`, so their names are the schema's own. Preprocess prepares the row
  into `_row`, and it renders through the UI Generator, so a text field's params and rules apply,
  transforms included, but for `defaultValue`, badges, CEL, `dataSource` and component-level
  `modes`, which the row drops. Group `modes` on `itemTemplate` are dropped too: the map is drawn
  as rows with Add/Remove, so hiding or locking it belongs on the map field.
- **Ignored options are reported**: what a rendered map can't use (`regex` on the map, `modes` on
  `itemTemplate`, CEL, a `dataSource`, component-level `modes` or a default / badge on a row's
  field, a `defaultValue` that isn't a map of strings, limits no map meets) is ignored at runtime
  with a dev warning (`lintMapFields`), and the Go validator reports `map-ignored-option` /
  `map-invalid-default` / `map-invalid-limits`.
- **Unique keys** are implied by the map and can't be switched off.
- **Row locks** — the form tells the rows it opened with (a saved map's, a default's) from the
  rows the user added since: `MapField` marks an appended row in the form data
  (`ADDED_ROW_FLAG`), and a form `reset()` with loaded values replaces the rows, mark included.
  A row field's `fieldParams.disabled` / `readOnly` applies to the first kind only: an added row
  is drawn and validated from `toAddedMapRow`, the row with them cleared. With `disableRemove`
  an emptied row of the first kind is an error rather than dropped. The map's `fieldParams.disableAdd`
  disables the Add button and `disableRemove` the Remove button of the rows the form opened with;
  both can be set per mode in the map's `fieldParams.modes`. The map's own `disabled` disables
  everything. The mark never leaves the form: the codec reads a row's `key` and `value` only.
- **Other shapes are ignored**: preprocess drops a map whose item template it doesn't implement,
  with several paths, or that doesn't own its path, like an unknown `uiType`; the Go validator
  reports `map-unsupported` / `map-multi-path` / `map-overlap`.

## Level 2 — Widget (host-rendered leaf)

```mermaid
flowchart TD
  W["Widget"] --> WU["uiType: widget"]
  W --> WT["widgetType<br/>(podSchedulingPolicy; affinity is internal)"]
  W --> WTG["_widgetTargets<br/>(set by preprocess)"]
```

- **Supported props:** `uiType: widget` and `widgetType`.
- **`_disabled?`** — engine key set by the group-level `modes` cascade (widgets have no
  `fieldParams`). `UIComponent` passes `WidgetRendererProps.disabled` when this is set, or when
  the host is loading defaults for edition; the renderer treats that as read-only because the
  host/section is disabled. A schema can't set `_disabled`.
- **`widgetType`** selects the renderer from the consumer's `WidgetRegistry` (edit) and
  `WidgetSummaryRegistry` (`label` + `View` + `digest` for the overview and wizard preview).
  Unknown types render nothing.
- **Location is defined per widget type** — a widget is unique, so there is no shared rule
  for where its data lives:
  - `affinity` (internal) binds one `path`, like a field.
  - `podSchedulingPolicy` is placed without `path` / `id`: preprocess resolves the paths it
    writes per provider and topology (`widgetTargetResolvers`) into `_widgetTargets`, which
    toggleable groups, payload merging and the overview read.

## Level 3 — fieldParams (by field type)

```mermaid
classDiagram
  class CommonFieldParams {
    label?
    defaultValue?
    disabled?
    autoFocus?
    helperText?
    tooltip?
    badge?
    badgeToApi?
    modes?
  }
  class NumberFieldParams {
    step?
    placeholder?
  }
  class QuantityFieldParams {
    unit?
    unitLabel?
    step?
    placeholder?
    badge? never
    badgeToApi? never
  }
  class TextFieldParams {
    placeholder?
    multiline?
    rows?
    minRows?
    maxRows?
    type?
    readOnly?
    variant?
    color?
    fullWidth?
    hiddenLabel?
    margin?
  }
  class TextType {
    <<enumeration>>
    text
    password
    email
    search
    tel
  }
  class SelectFieldParams {
    multiple?
    displayEmpty?
    defaultOpen?
    readOnly?
  }
  class SelectStaticOptions {
    options?
  }
  class SelectDynamicOptions {
    optionsPath?
    optionsPathConfig?
  }
  class ToggleFieldParams {
    <<CommonFieldParams>>
  }
  class SecretFieldParams {
    definition
    createLabel?
    readOnly?
    defaultValue? never
  }
  class HiddenFieldParams {
    <<CommonFieldParams>>
  }
  class MapFieldParams {
    addButtonLabel?
    defaultValue? map
    disableAdd?
    disableRemove?
  }
  CommonFieldParams <|-- NumberFieldParams
  CommonFieldParams <|-- QuantityFieldParams
  CommonFieldParams <|-- TextFieldParams
  CommonFieldParams <|-- SelectFieldParams
  CommonFieldParams <|-- ToggleFieldParams
  CommonFieldParams <|-- SecretFieldParams
  CommonFieldParams <|-- HiddenFieldParams
  CommonFieldParams <|-- MapFieldParams
  TextFieldParams --> TextType : type
  SelectFieldParams <|-- SelectStaticOptions
  SelectFieldParams <|-- SelectDynamicOptions
  note for SelectFieldParams "options XOR optionsPath + optionsPathConfig"
  note for QuantityFieldParams "unit is a Kubernetes suffix; omit step for any fractional value"
  note for SelectDynamicOptions "optionsPathConfig: labelPath, valuePath, defaultValuePath? (create-only pre-selection)"
```

## Level 3 — validation (by field type, mode-aware)

```mermaid
classDiagram
  class CommonValidation {
    required?
    regex?
    celExpressions?
    modes?
  }
  class NumberValidation {
    min?
    max?
    gt?
    lt?
    int?
    multipleOf?
    safe?
  }
  class QuantityValidation {
    <<NumberValidation>>
  }
  class TextValidation {
    min?
    max?
    length?
    email?
    url?
    uuid?
    trim?
    toLowerCase?
    toUpperCase?
  }
  class SelectValidation {
    <<CommonValidation>>
  }
  class ToggleValidation {
    regex?
    celExpressions?
    modes?
    required? never
  }
  class HiddenValidation {
    <<CommonValidation>>
  }
  class MapValidation {
    required?
    min?
    max?
    modes?
    regex? never
    celExpressions? never
  }
  CommonValidation <|-- NumberValidation
  NumberValidation <|-- QuantityValidation
  CommonValidation <|-- TextValidation
  CommonValidation <|-- SelectValidation
  CommonValidation <|-- ToggleValidation
  CommonValidation <|-- HiddenValidation
  CommonValidation <|-- MapValidation
```

- **modes (mode-aware)** — `{ [FormMode]: <same rules> + inheritShared? }`.
- **`toggle`** — `required` is always optional (`never`).
- **`select` / `hidden`** — common rules only.
- **`secret`** — `text` rules; the value is the Secret's name.
- **`quantity`** — same numeric rules as `number`; bounds and CEL see the number in `unit`.
- **`map`** — rules on the count of filled rows; `required` means at least one. A count issue
  sits at the map's `root`, beside its rows' issues, and so does the issue of a CEL rule set
  on the map. A rule, on the map or on another field, reads the map by its path as the map it
  writes (unset when it has no entries). A rule on a row's field waits for `self`.
  The limits
  are `min` / `max`, the names `text` and `number` use for their own size; OpenAPI's
  `minProperties` / `maxProperties` stay in the API schema.

## Reserved Keys

A key starting with `_` on a component is the engine's: preprocess derives `_normalized`, `_row`,
`_toggleable`, `_widgetTargets` and `_disabled` (the group-level `modes` cascade's mark on a group
or widget), and `MapField` sets `_renderOverrides` on the row fields it
renders. `stripEngineKeys` drops any such key a schema sets before anything reads it, and the Go
validator reports it (`reserved-key`).

## Cross-Cutting Concepts

| Concept                        | Meaning                                                                                                                                                                                                                          | Status      |
| ------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------- |
| **FormMode**                   | `new · edit · restore · import` controls `modes` at four levels: component `uiType`, `fieldParams`, `validation`, and group `hidden` / `disabled` / `description`                                                                | implemented |
| **multi-path**                 | `path: [a, b]` writes the same value to all targets                                                                                                                                                                              | implemented |
| **dataSource / API providers** | `dataSource: { provider }` names an API-backed option source; preprocess dev-validates the provider key, and at runtime `DataSourceField` loads the options through the registry (`DataSourcePrefetcher` sets defaults on mount) | implemented |
| **CEL validation**             | Cross-field validation rules declared via `celExpressions` (with an `original` namespace available in edit mode)                                                                                                                 | implemented |
| **CEL conditional rendering**  | Show / hide fields based on another field value through a generic mechanism                                                                                                                                                      | 🛠️          |
| **group kernel**               | `bordered`, `toggleable` (form-only switch); planned: `collapsible`, persisted `gate` ([#3290](https://github.com/openeverest/openeverest/issues/3290)), `direction`                                                             | partial     |

## To Consider

- **Disabling a group (including a toggleable switch)** — covered by group-level `modes` (`hidden` / `disabled` / `description` per form mode) in [#3080](https://github.com/openeverest/openeverest/issues/3080). Conditional disabling via CEL depends on [#1837](https://github.com/openeverest/openeverest/issues/1837).
- **`fieldParams.badge` / `badgeToApi`** — inherited by most field types through `CommonFieldParams`; visual badge rendering is supported for `number` and `select`, while `text` / `toggle` / `hidden` have asymmetric behavior. **`quantity` forbids both** (`never`) and skips them in `extractBadgeMappings` — use `unit` / `unitLabel` instead.

  When `badgeToApi` is set on a `number` (or other non-quantity) field, the badge also acts as the value's **unit**: applied on write and converted back on read by `stripBadgeFromValue` (`badge-to-api`), which the overview cards reuse for display. The unit semantics, conversion rules and supported-unit list are documented for users in [number-field](../../ui-generator/components/number-field.md#unit-badge). For resource quantities prefer [quantity-field](../../ui-generator/components/quantity-field.md).

## Metadata

- Owner: UI
- Status: current
- Last updated: 2026-12-24
