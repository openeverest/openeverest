# UI Generator (modules, functions, principles)

> Mirrors the code in `components/ui-generator/` and the types in `ui-generator.types.ts`.

The schema goes through 5 stages: **Preprocess → (Build-Zod ‖ Defaults ‖ Render) → Postprocess**.
Key principle — **path metadata is computed once** in preprocess and reused by all stages
(no repeated tree traversal).

```mermaid
flowchart TD
  PRE["1. Preprocess"] --> ZOD["2. Build-Zod"]
  PRE --> DEF["3. Defaults"]
  PRE --> REN["4. Render"]
  ZOD --> RHF["react-hook-form"]
  DEF --> RHF
  REN --> RHF
  RHF --> POST["5. Postprocess"]
```

## 1. Preprocess

**Files:** `utils/preprocess/`
**Input:** raw `TopologyUISchemas` + `Provider` object. **Output:** normalized sections.

- **`preprocessSchema(schema, provider, formMode?)`** — for each component:
  - **`stripEngineKeys`** (`strip-engine-keys.ts`) — runs before anything reads the schema and
    drops (dev warning) every key starting with `_` from a component, the `itemTemplate` of a map
    or a list and the fields in it included: those are the engine's own
    (`_normalized`, `_row`, `_toggleable`, `_widgetTargets`, `_renderOverrides`), and a later stage
    would take a schema-set one for the engine's, e.g. a widget's `_widgetTargets`, which no
    resolver overwrites when the widget has none.
  - **`withNormalizedPathMeta`** → `_normalized.sourcePath` / `targetPaths` (parses `path` — a string
    or an array for multi-path). Map and list fields require one string path.
    This is the only place paths are parsed.
  - **`resolveSelectOptions`** — `optionsPath` → static `options[]` (reads the array from the Provider
    by path, maps `labelPath` / `valuePath`). The `defaultValue` is then the schema's own
    `defaultValue`, else (create only) the option named by `optionsPathConfig.defaultValuePath`
    (e.g. the Provider's `spec.defaultVersion`), else the first option. A `defaultValuePath` that
    resolves to a value outside the options falls back to the first option with a dev-time warning.
  - **`dataSource` validation** — for a component with `dataSource: { provider }`, warns (dev-time) if
    the provider is not registered. Options are not resolved here — they are loaded at runtime by
    `DataSourceField` and prefetched by `DataSourcePrefetcher`.
  - **`resolveRowsFields`** (`utils/rows-field/resolve-rows-fields.ts`) — runs first, over the
    whole topology, and drops (dev warning) a `map` or a `list` field whose item template
    `isRowsComponent` doesn't accept, one with no path or several paths (an edit reads only the first), or one
    whose path another field writes, sits in or writes inside: such a field writes its whole
    value. A dropped field is not rendered, validated or sent, and an edit keeps its saved
    value. The toggleable rules below don't see it. See
    [Rows fields](#rows-fields-map-and-list).
  - **`lintRowsFields`** (`utils/rows-field/lint-rows-fields.ts`) — warns (dev-time) about what a
    rendered map or list ignores or can't use: `regex` on the field, CEL, a `dataSource` or a
    default / badge on a row's field, the rules that have nothing to check on its kind (`unique`
    on a map, `required` on a list's item), a `defaultValue` that isn't in the shape the field
    writes (`getSchemaDefault` ignores it), limits no value meets, and limits no form can meet: in
    a mode whose form starts from the default (`new`, `import`; a preset picked in `new` isn't
    taken into account), `disableAdd` with fewer default entries than `required` / `min` need, or
    `disableRemove` with more than `max` allows.
  - **`withRow`** (`utils/rows-field/rows-field-kinds.ts`) — prepares the row from the field's
    `itemTemplate` into `_row`, and gives the field the `fieldParams` a schema may leave out. A
    map's row is the group as the schema writes it. A list's is a
    `line` group of the one item field, given `path: value` (`toListRow`). `prepareRow` then names
    each field `Key` or `Value` until the schema says otherwise, and takes away what a row can't
    act on yet (`defaultValue`, `badge`, `badgeToApi`, `celExpressions`, `dataSource`,
    component-level `modes`). A row field is the key or the value by its `path`
    (`getRowFieldRole`), not by its name. `applyModeOverrides` reaches into `_row` too. A form that
    skips preprocess gets the same row from `getRow`.
  - **`resolveToggleable`** (`utils/toggleable/toggleable.ts`) — sets
    `_toggleable: { switchName, childPaths }` on a `toggleable` group. The switch is
    named after the group's key path (`toggleable-switches.advanced~monitoring`), so form modes
    never change it. The group degrades to `bordered` (dev warning) if a key is outside
    `[A-Za-z0-9_-]`, it has no path-bound fields, it is nested in another toggleable, or a field
    outside it writes one of its paths.
  - **`findUnguardedCelReferences`** (`utils/toggleable/find-unguarded-cel-references.ts`) —
    warns (dev-time) when a CEL rule outside a working toggleable reads one of its paths without
    `has()` on that exact path: while the group is off the path is absent and the rule fails.
  - The Go validator `provider-runtime/uischema` applies the same map, list, toggleable, lint and
    reserved-key rules to provider schemas, and `provider-sdk generate` rejects a schema that breaks one. Every file in
    `provider-runtime/uischema/testdata/` is a case set both are tested against
    (`utils/preprocess/preprocess-shared-cases.test.ts` here), so a rule changes on both sides.
- **`applyModeOverrides(sections, formMode)`** (`apply-mode-overrides.ts`) — applies `modes` overrides
  for the current `FormMode`. `preprocessSchema` runs it last when given a `formMode`: the create
  wizard (`useSchema`) passes its mode, so defaults, validation, render and postprocess all see the
  same fields. The section edit modal calls it directly.

**Principle:** after this stage the tree is ready — nothing parses paths again.

## 2. Build-Zod (validation)

**Files:** `utils/schema-builder/`
**Input:** normalized sections. **Output:** `z.ZodTypeAny` for `zodResolver` (react-hook-form).

- **`buildZodSchema(schema, topology, options?)`** — full wizard. `useUiGenerator` passes the
  wizard's `formMode`, which selects the `validation.modes` branch.
- **`buildSectionZodSchema(sectionKey, sections, options?)`** — section edit modal: rules are built
  only for the target section, the root uses `.passthrough()`, but **CEL is collected from all
  sections** (cross-field rules).
- For each component, internally:
  - **`resolveValidationForMode(validation, formMode)`** — merges base rules and `modes[formMode]`
    (scalars replace, `celExpressions` append, `inheritShared: false` ignores the base).
  - **`buildShapeFromComponents`** — `ZOD_SCHEMA_MAP[uiType]` (base zod type) +
    `applyValidationFromSchema` (min/max/regex/required/…) + CEL expression collection. A field
    without `validation` is optional, like a validated field without `required: true`.
    A `map` or a `list` field gets `buildRowsFieldSchema` (`utils/rows-field/`) even without
    `validation`: it validates the rows the form keeps against the row's own fields (their shape
    built by this same `buildShapeFromComponents`), plus what the field's kind asks of the part of
    a row its entry goes by (a map's key: one in every filled row, and unique; a list's value:
    unique only with `validation.unique`), and `required` / `min` / `max` on filled rows. Empty
    rows pass. A count issue goes to the field's `root`, where RHF keeps an array's own error, so
    it sits beside the rows' issues instead of replacing them. Its output is each filled row as
    its fields parse it (e.g. a trimmed key), and duplicates are found on that.
    The row's shape is built twice. A row the form opened with is checked against the row as it
    is, so a disabled field of it skips its rules like any disabled field. A row the user added
    (marked in the form data, see [Render](#4-render)) is checked against `toAddedRow(row)`,
    the row with its fields' `disabled` cleared, so the field's rules apply to it. A disabled map
    or list skips validation whole, added rows too.
    An array that holds something other than rows, as a form that loads a saved list unconverted
    ends up with, fails at `root`: its inputs don't show what would be saved.
  - **`convertToNestedSchema`** — flat fields → nested `z.object`. A parent object is optional when
    all of its fields are, so edit mode accepts an instance that lacks it (e.g. no
    `spec.components.engine.parameters` when Engine configuration is unset).
  - **`applyCelValidation(schema, celExprs, originalData?, toggleables?, celValueReaders?)`** —
    attaches CEL (in edit mode the `original` namespace — persisted instance data — is available).
    A rule evaluates the form's values, except at the paths of fields whose codec has `toCel`
    (`getCelValueReaders`, `readValuesForCel` in `utils/field-codecs/`): a `map` or a `list` is
    read as what it writes, so a provider writes the rule against the API. That is the map or the
    array of scalar values, and nothing while it has no entries: the path is removed along with the
    objects that leaves empty, as
    postprocess does for the payload, and a rule asks for it with `has()`. Reading never adds a
    value where the form holds none. `original` is read the same way. A path with no parent
    (`labels`) can't be asked for with `has()`, so it stays as the form holds it. A `quantity`
    has no `toCel`: a rule compares the number in `unit`.
  - **CEL dependencies** — `extractCelFieldPaths` collects the dotted paths of an expression
    (quoted strings left out, so a map key like `'example.com/role'` isn't one), and the form
    re-runs the rule when a field at one of them changes (`useCelValidation`).
    `watchFieldsReadByCel` turns a path inside a `toCel` field (`spec.labels.team`, or the
    `spec.args.all` of a macro) into that field's path (`spec.labels`, `spec.args`): the form has
    one field for the whole value.
  - **Toggleable children** — `schema.or(z.any())`; the real rules run in
    `applyToggleableValidation` only while the switch is on, and their CEL carries `activeWhen`.
    CEL on other fields sees switched-off paths as absent and re-runs when the switch flips.
    Limitation: both are root `superRefine`s, so zod skips them while another field has a type
    error.

**Principle:** validation is **mode-aware** and **declarative** — providers don't write resolvers by hand.

## 3. Defaults

**Files:** `utils/default-values/`
**Output:** a `defaultValues` object for `useForm`.

- Collects initial values from `fieldParams.defaultValue` (create). A `secret` field never takes
  one: a Secret is namespaced, while the schema is cluster-wide (`getSchemaDefault`).
- **Field codecs** (`utils/field-codecs/`) — a field whose form value differs from its API value
  has a codec: `toForm` (a saved value → the form), `toApi` (the form → the API, given the value
  stored at the same path), `defaultToForm` (a schema default → the form, when the default is
  written in the API shape), `emptyToForm` (what the form holds with nothing saved and no
  default, when not the type's empty value), `toCel` (what a CEL rule reads, when not the form's
  value) and `ownsWholeValue`. `getFieldCodec(component)` returns it, and the stages below call
  it instead of branching on the field type. Map, list, and quantity fields have codecs.

  - **map** (`utils/map-field/map-field-codec.ts`) — rows (`[{ key, value }]`) in the form, a map
    in the API and in the schema's `defaultValue`; owns its whole value. It reads a row's `key`
    and `value` only, so the mark of an added row (`ADDED_ROW_FLAG`) stays in the form: it reaches
    neither the API, nor CEL, nor a read-only view.
  - **list** (`utils/list-field/list-field-codec.ts`) — rows (`[{ value }]`) in the form, since a
    form array holds objects, an array of numbers or strings in the API and in `defaultValue`;
    owns its whole value. Rows are written in their order, and a row with no value is left out.
    An incompatible saved shape is wrapped instead of interpreted as form rows. The renderer
    shows an explanation; the codec unwraps the original value for CEL and submission.
  - **quantity** (`utils/quantity/quantity-codec.ts`) — a number in `unit` in the form and in
    the schema's `defaultValue`, a Kubernetes quantity string in the API.

  A new field type that converts adds its resolver to `RESOLVERS` in `field-codecs.ts`; no stage
  changes. Zod transforms can't do the conversion: the create wizard runs the generated schema in
  a `superRefine`, so its output never reaches submit.

- The map's and the list's codecs are built by `createRowsFieldCodec`
  (`utils/rows-field/rows-field-codec.ts`) from the kind's conversions. They give the form one
  empty row when a saved value or default has no entries, and when the field has no value. The row
  is marked as added, so it is not written to the API, counted, or read by CEL. It comes with the
  form's initial values, so those values equal `defaultValues` and the form is not dirty. This
  matters to flows that use dirty state, such as the wizard's leave guard and restore reset, a
  dialog's close-on-click-outside, and the monitoring destination's restart notice.
- The empty row represents no value and does not override a real value. `withEmptyFormValues`
  supplies it to fields that have no value in forms without defaults, such as the section edit
  modal. `withoutEmptyFormValues` removes it before a topology merge can fill an unset field from
  the new topology's defaults.
- `getSchemaDefault` reads a default through the codec's `defaultToForm`, when it has one.
  A field with no usable default gets `getEmptyFormValue`: the codec's `emptyToForm`, or otherwise
  the empty value for its type.
- **Topology switch** (create wizard, no preset) — `useDatabaseFormSync` calls
  `switchTopologyValues` (`utils/topology-scope/`). It drops values belonging only to the
  previous topology using RHF form-ID paths, then merges the new topology's defaults over the
  remaining values. Switching back therefore starts from defaults rather than stale values. A
  map or list with no entry counts as unset, so its empty row gives way to the new topology's
  default; rows the user filled remain.
- **`extractInstanceValues`** — reads values from the instance (by `sourcePath`). In edit it uses
  **only** the instance, so edit doesn't inject defaults and what it returns can be laid over
  defaults (a section form does). In restore and for a preset it
  falls back to schema defaults. A field hidden in the mode has no `sourcePath`, so restore doesn't copy its
  value from the source. A field with a codec is read through its `toForm`: a `quantity` into a
  number in `unit` (or cores / bytes when `unit` is omitted), a `map` or a `list` into rows.
- **Toggleable switches** — `false` on create; when values come from an instance or preset, on
  if any of the group's `childPaths` has a value.

## 4. Render

**Files:** `ui-generator.tsx`, `utils/component-renderer/`, `ui-component/`, `api-providers/`

- **`<UIGenerator sectionKey sections root providerObject formMode namespace />`** — entry component.
  - **`root`** (optional) — the form path where the host mounts the section's own object, e.g. a
    secret's data at `stringData`. Field names and toggleable switches become `<root>.<path>`. The
    other stages stay relative, so the host nests the section's zod schema and defaults under
    `root`, prefixes `celDependencyGroups` with it, and postprocesses `formData[root]`.
- **`UiGeneratorProvider`** (context) — provides `provider`, `formMode`, `namespace`, `root`, and
  loading down the tree, plus `generator` (the UIGenerator itself) so a field that embeds a form,
  like the secret field's create modal, renders it without depending on UIGenerator directly (a
  circular dependency).
- **`orderComponents(components, componentsOrder)`** — field order.
- **`renderComponent({ item, name, root })`** — recursive traversal:
  - `group` / `hidden` → recurse into nested `components`;
  - leaf → `generateFieldId(item, name)` joined with `root` (form field name) →
    - `secret` → `SecretField`; `map` and `list` → `RowsField` (`rows-field/`): `useFieldArray`
      rows, each rendered by
      `renderComponent` from the row group under `root` `<path>.<index>` (so row fields are
      ordinary fields; `_renderOverrides` names them `Key 2` etc. and has a value its input cuts
      off shown on hover, see `TruncatedValueTooltip`), with add / remove buttons, the
      field's own error (`root`), and re-validation of the whole field (`useRevalidateRows`) when
      what a row's entry goes by changes (a map's key, a list's value) or a row fills or empties,
      since a duplicate, the count and a value without a key
      span rows. The Add button appends a row marked as added (`createAddedRow`, the
      `ADDED_ROW_FLAG` key of the row in the form data). The rows a form is initialised with, or
      `reset()` with loaded values (an instance, a restore source, a preset, defaults), come from
      the codec, unmarked, so they are rows the form opened with; the one empty row of a field
      with no entries is marked. The topology switch resets the
      form with its current values and keeps the marks. For a marked row `toRowAtIndex` clears a
      row field's own `disabled` and `readOnly` (`toAddedRow`), and `fieldParams.disableRemove`
      leaves its Remove button enabled; `fieldParams.disableAdd` disables Add. The field's own
      `disabled` disables all of it, marked rows too. The field never shows no rows: its values
      come with one empty row (see the codecs above), and removing the last row replaces it with
      one. `getRowAccess` decides each row: a marked row is disabled under `disableAdd`, where it
      can only be that empty row, and the Remove button of the only row is disabled while the row
      is empty. Between the label and the first row, the field shows its count or CEL error
      in place of its helper text. Row-specific errors stay under the input they belong to;
    - has `dataSource` → `<ComponentErrorBoundary><DataSourceField><UIComponent/></DataSourceField></ComponentErrorBoundary>`
      (the wrapper loads options through `api-providers/registry` and sets a default via `useEffect`);
    - otherwise → `<ComponentErrorBoundary><UIComponent/></ComponentErrorBoundary>`.
- **Field registry** — `buildSectionFieldRegistry` reads the normalized path metadata once and
  exposes two views: `targetToField` maps every API target (including secondary multi-path
  targets) to the field name registered in react-hook-form, while `fieldToStep` maps paths to
  wizard steps for error routing. Consumers that need to attach a runtime error use the
  registered field view; consumers that only navigate to a step use the step view.
- **`UIGroup`** — picks the wrapper by `groupType`. `ToggleableWrapper` mounts the body only
  while the switch is on; turning it on focuses the first field without validating untouched ones.
- **`UIComponent`** — maps `uiType` to a concrete input (`@openeverest/ui-lib`: SelectInput / TextInput /
  SwitchInput …). `quantity` reuses the number TextInput; the adornment is `unitLabel ?? unit`,
  and omitting `step` applies HTML `step="any"`.

**Principle:** every component is isolated by `ComponentErrorBoundary` — a single failing field doesn't break the form.

### API-backed select fields (`dataSource`)

`dataSource.provider` connects a select to API options through three layers:

```mermaid
flowchart TD
  REG["1. Registry<br/>api-providers/registry.ts<br/>register(key, entry)<br/>useProviderOptions(key, params)"]
  PROVIDERS["2. Provider registrations<br/>api-providers/providers.ts<br/>storageClasses"]
  RUNTIME["3. Runtime"]
  PREFETCH["DataSourcePrefetcher<br/>prefetches options per provider<br/>sets defaults on form mount"]
  FIELD["DataSourceField<br/>wraps one select<br/>patches fieldParams.options<br/>handles loading/error/empty states"]

  PROVIDERS --> REG
  REG --> RUNTIME
  RUNTIME --> PREFETCH
  RUNTIME --> FIELD
```

`getDefaultValues()` runs synchronously before the API responds, so `dataSource` fields start with
an empty value. The default is set asynchronously in two places: `DataSourcePrefetcher` on form
mount and `DataSourceField` when the specific field renders. Both check the current value via
`getValues(path)` before writing: a value that is among the options is kept, an empty one gets the
first option, and one no longer among the options is replaced with the first option, or cleared
when there are none.
In `edit` mode `DataSourceField` doesn't auto-select at all — the same rule `extractInstanceValues`
applies to schema defaults: the form shows the stored spec as-is, so a value that is unset or no
longer among the options stays untouched instead of being written into the spec on save. A stored
value missing from the options is appended to the select's options (labelled as unavailable once
the options have loaded), so the select shows what the spec holds. It is taken from the form's
`defaultValues`, so it stays listed after the user picks another option and the pick can be undone.
The appended option only affects rendering: the select's zod schema is built from the section
schema, where `dataSource` fields have no static `options`. Once the options have loaded, the
helper text explains an unavailable stored value (without claiming a cause) or an empty one (via the
registry entry's `unsetValueHint`); it reads the current value with `useWatch`, so it clears as soon
as the user picks another option.
When the options are empty, the provider's `emptyHint` (e.g. no `storage-classes` read), if any,
replaces the generic empty helper text. The edit-mode explanation above takes precedence over both:
an empty list doesn't change what the spec holds, so the field keeps saying that the stored value
is kept (or what an unset one means) instead of why the list is empty.
A resource created from the provider's `emptyStateFallback` is a separate path: the fallback calls
`onCreated(value)` once the refetched options include it, and `DataSourceField` sets it as a user
change (`shouldDirty`) in every mode — the user picked it, so the edit rule doesn't apply. The
fallback waits for the refetch as a safeguard: in create modes the reconcile could reset a value
that isn't among the options yet if the options update without it.

`DataSourcePrefetcher` skips fields of switched-off `toggleable` groups, so a disabled section
triggers no request. With `autoSelect={false}` it still prefetches the options but writes no value;
the create wizard passes it while a preset is selected, because the preset's spec is sent verbatim
and an auto-selected option would only show in the preview (e.g. a storage class the preset leaves
to the cluster default).

### Secret fields on a namespace switch

The create wizard mounts only the active step, so a `secret` field misses a namespace switch on
the first step. `SecretNamespaceSync`, mounted next to `DataSourcePrefetcher` while no preset is
selected, lists the definition's secrets in the new namespace and clears picks it doesn't have.
Read-only and disabled fields keep their value.

## 5. Postprocess

**Files:** `utils/postprocess/`
**Input:** form data (RHF). **Output:** a clean API payload.

- **`postprocessSchemaData(formData, { schema, selectedTopology })`**:
  - **`dropOtherTopologyValues`** (`utils/topology-scope/`) — removes values bound only by other
    topologies' paths, walking all sections regardless of `sectionsOrder` (leftovers from a topology
    switch, e.g. `spec.components.mixCoord` after switching Milvus cluster → standalone). Paths shared with the selected topology, or nested under/over one of its paths, are
    kept; values no topology binds (`dbName`, `backup`, …) are untouched.
  - **`extractMultiPathMappings` / `applyMultiPathMappings`** — one value → all `targetPaths`.
  - **`writeFieldsInApiShape`** (`utils/field-codecs/`) — every field with a codec is written
    through its `toApi`, at each path it writes. Runs after multi-path, so each path is compared
    with what is stored at that very path, and before badges. Walks all sections regardless of
    `sectionsOrder`: the values of a section left out of it are sent too.
    - **quantity** — number in `unit` → quantity string (`10` → `"10Gi"`). When `originalData` is
      set and the form number still equals the stored quantity, the stored string is kept
      (`"10240Mi"` stays).
    - **map** — rows → the map; empty rows are dropped, and no filled row leaves the path unset.
      A value that isn't rows, like a saved map a form loaded as it is, is left untouched.
    - **list** — rows → the array of their values, in the order of the rows; the same goes for
      empty rows, no filled row and a value that isn't rows.
  - **`extractBadgeMappings` / `applyBadgesToFormData`** — unit suffix (`8` → `8Gi`). Skips
    `quantity` fields (they use `unit`, not `badge` / `badgeToApi`).
  - **`getInactiveToggleablePaths`** — returns the `childPaths` of switched-off toggleable groups;
    they are deleted together with the form-only `toggleable-switches` key.
  - **`mergeSectionEdit(..., apiDefaults)`** — section edit applies those deletes to the saved spec.
    An object they leave with nothing but `apiDefaults` that no other field writes is removed too.
    The host passes the defaults, so UI Generator knows no component names.
  - **`removeEmptyFieldValues`** — strip `undefined` / `null` / `""`, and the objects that leaves
    empty. It doesn't look inside the value of a field that owns it whole (`getWholeValuePaths`),
    a map or a list: in a map an empty string is an entry, like a label with an empty value.

**Principle:** the mapping source is the same `_normalized` computed in preprocess.

## Rows fields: map and list

**Files:** `utils/rows-field/`, `utils/map-field/`, `utils/list-field/`, `rows-field/`

A `map` and a `list` are one kind of field to the engine: a field the form edits as rows
(`useFieldArray`) and writes whole to one path. Everything about rows is written once, in
`utils/rows-field/` and the `RowsField` component, and takes what differs from the field's
`RowsFieldKind` (`getRowsFieldKind`). The stages have one branch for both (`isRowsComponent`), or
none where a codec does the work.

| Shared (`utils/rows-field/`, `rows-field/`)                                             | Per kind (`utils/map-field/`, `utils/list-field/`)                                       |
| --------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| `RowsField`: label, Add, rows, Remove, divider, locks, errors, re-validation, focus     | The row template: a map's is the authored group; a list's is built from its item         |
| `createRowsFieldCodec`: the codec, with the one empty row of a field with no entries    | The conversions: rows to an object, rows to an array, and back                           |
| `prepareRow` / `toAddedRow`: the row as drawn, and as a row added since draws it        | What a row holds (`roles`): `key` and `value`, or `value` alone                          |
| `buildRowsFieldSchema`: rows, filled-row count, `root` issue, added rows, the output    | What an entry goes by (`identity`) and when it must be unique (`isUnique`), its messages |
| `resolveRowsFields`: one path, owned alone                                              | The default check (`isValidDefault`) and the rule-name prefix (`uiType`)                 |
| `lintRowsFields`: ignored options, limits                                               | The rules with nothing to check (`ignoredRules`, `ignoredRowFieldRules`)                 |
| `getRowsFieldDisplayEntries`: the entries a read-only view shows, masked like the input | The entries of a value (`toEntries`)                                                     |

In the shared code, `rows-field-kinds.ts` alone tells the two apart by `uiType`. A third kind,
such as a list of objects, adds its `RowsFieldKind` and its row template there, and its codec to
the codec registry.

A read-only view (wizard preview, instance overview) shows either as ui-lib's `KeyValueSummary`:
an entry count that opens a table in a dialog, with a key column only when the entries have keys.

## Section edit modal flow

```mermaid
flowchart TD
  OVERVIEW["Overview page<br/>(polls the instance)"] --> EDITABLE["isSectionEditable(section, Edit)"]
  EDITABLE --> MODAL["SectionEditModal<br/>keeps the instance it opened with"]
  MODAL --> MODE["applyModeOverrides(sections, Edit)"]
  MODE --> SIZES["getMissingSizes + withSizes:<br/>unset storage sizes from the status"]
  SIZES --> VALUES["withEmptyFormValues(<br/>extractInstanceValues(editSections, instance))"]
  VALUES --> ORIGINAL["originalDataForCel =<br/>withProvisionedOriginals(<br/>stripBadges(deepMerge(instance, defaultValues)))"]
  ORIGINAL --> ZOD_EDIT["buildSectionZodSchema(…, { originalData })"]
  MODE --> ZOD_EDIT
  ZOD_EDIT --> FORM["FormDialog + UIGenerator"]
  VALUES --> FORM
  FORM --> SUBMIT["submit"]
  SUBMIT --> MERGE["mergeSectionEdit(editSections):<br/>postprocessSchemaData → deepMerge into spec<br/>→ delete switched-off toggleable paths<br/>→ remove objects left with only API defaults<br/>(and parents left empty)<br/>→ replace widget, map and list values whole"]
  MERGE --> CHANGED["rebaseEdits(form as opened → form as submitted,<br/>onto the opened instance):<br/>only what the user changed"]
  CHANGED --> UPDATE["useUpdateDbInstanceWithConflictRetry"]
  UPDATE -->|"409"| LATEST["read the latest instance,<br/>rebaseEdits the change onto it"]
  LATEST -->|"no conflicts"| UPDATE
  LATEST -->|"the same value changed"| REFUSED["InstanceConflictAlert names the fields,<br/>the form stays open"]
  UPDATE -->|"422"| INVALID["SectionEditValidationAlert shows the API message<br/>and what keeps a switched-off component"]
  REFUSED -->|"Load latest values"| MODAL
  UPDATE -->|"saved"| CLOSED["the form closes"]
```

The edit modal reuses the same `UIGenerator` but validates only the target section via
`buildSectionZodSchema`; other fields pass through `.passthrough()`, while CEL dependencies are
collected from all sections.

CEL's `original` is built from the same read as the form (`extractInstanceValues`), so a
`quantity` disk rule like `size >= original.size` compares numbers (`10 >= 10`), not
`10 >= "10240Mi"`. Legacy `badgeToApi` fields are still stripped on top.

A storage size is the exception: `withProvisionedOriginals` lowers `original` to the size the
volumes have when they are smaller than the spec asks for. After an expansion that failed, the
user can then go back to the size the volumes kept, and a provider's no-shrink rule needs no
change for it. A volume larger than requested keeps the requested size as `original`, so an
untouched field stays valid.

When a component's storage class doesn't expand volumes, `applyRuntimeOverrides` locks its size
field: always for the engine, and for another component once the provider reports its size, since
until then it may have no volumes.

While the volumes are smaller than requested, the modal shows both sizes above the fields. When the
storage class doesn't expand volumes, the field stays editable and `withStorageSizeCheck` accepts
only the size the volumes have, or the requested one left as it is, so that the user can still save
the other fields. It checks what the form would write rather than the schema, so a provider has
nothing to declare.

An instance stored before `storage.size` was required may have none, and the provider applies no
change to it until the size is set. So the modal fills it with the size the volumes have
(`status.components[].storage.size`, `utils/provisioned-storage/` of the app) when the storage has
no size or its field is `required`, says so above the fields, and writes it with the edit of any
section. Any other empty size stays empty: a provider may give it a meaning, such as "the same as
the engine". When the provider reports no size, nothing is filled and the user enters it: for a
`required` size, `withUnknownSizesAsZero` puts zero in CEL's `original`, so that a no-shrink rule
accepts any size instead of failing on the missing one.

Edits made outside the modal (monitoring, backups) need the size as much, so
`useUpdateDbInstanceWithConflictRetry`, which saves every edit of an instance, adds it to a storage
that has none and says so once saved. A size the edit itself removed, such as with a switched-off
toggle, isn't put back. The hook has no schema to look at, so a component with no storage
at all is filled by the modal only, when its field is `required`.

The form shows the instance and no defaults, so `withEmptyFormValues` gives a map or a list the
instance has no value for its one empty row. A rule reads such a field as unset, in the form and
in `original` alike.

The update replaces the whole instance and `deepMerge` keeps keys missing from the form, so
`mergeSectionEdit` deletes the paths of switched-off toggleable groups explicitly, with parents
left empty or with nothing but API defaults (`INSTANCE_COMPONENT_API_DEFAULTS`, which a test checks
against the CRD).

A 422 is shown in the form until the user changes it. `getSectionEditValidationIssue` blames a toggle
only if the API refuses to lose a value this save removed, the value belongs to that toggle, and the
topology marks the component `optional`. The alert then lists what is left in the component. For any
other 422 it shows the API message alone.

Widget, map and list values are written whole for the same reason: a map entry removed
in the form would otherwise survive the merge. The merge gets the same mode-applied sections the
form was read and rendered with: a field the edit mode hides isn't in the form, so it is neither
replaced nor deleted.

The page keeps polling while the form is open, but the fields keep the values they opened with. So
the modal holds on to the instance it opened with and saves against that one: against the polled
one, a value somebody else changed in the meantime would look like the user's own edit and be
reverted.

The form writes every field of the section, some not as they are stored (a quantity in another
unit, one field that writes two paths). `rebaseEdits` therefore compares the form as submitted with
the form as opened, both merged into the same instance, and keeps only the difference.

The API server answers 409 to an update made from an older `resourceVersion`, also when only the
status moved on. `useUpdateDbInstanceWithConflictRetry` then reads the latest instance, puts the
user's change on it with the same `rebaseEdits` and sends it again, for up to 5 seconds. It gives up
at once when a path the user changed has another new value in the latest instance. A list is one
value here, so changes to different entries of the same list conflict. Nothing is saved then: the
hook fails with an `InstanceConflictError`, and the form stays open with what the user typed.

Saving again from the same instance would be refused again, so the form shows an
`InstanceConflictAlert` with the labels of the changed fields. Its "Load latest values" makes the
latest instance the one the form starts from, and the form is built anew with its values. When the
5 seconds run out without such a path, the form shows only a toast: the same edit can go through on
the next try.

How a value converts for the API (a quantity's unit, a badge, a number) depends on those sections
alone, so an instance that leaves out the optional `spec.topology.type` converts like any other.

Which sections those are does depend on the topology. When the instance names none, it runs the
provider's `spec.defaultTopology` (`getInstanceTopology`), and the overview edits it with that
form, without writing the topology into the instance. If the topology it runs has no form, no
sections are shown and the page says why. When the provider declares no default but has one topology,
that one is used. When it has several, nothing says which one the instance runs, so the overview
shows its values with the first topology's sections, offers no edit and says why
(`getPossibleTopologies`).

The create wizard starts with the same `spec.defaultTopology`, or with the first topology of the
schema when none is declared (`getDefaultTopology`). A default without a form is kept and marked
invalid (`getDBWizardSchema`), so the user has to pick a topology that has one: the topology can't be
changed later, so another one is never picked for them.

## Section forms

A section rendered as a form of its own, outside a provider topology (today a monitoring class's
destination, credentials and Instance entry forms), goes through the same stages via
`utils/section-form/`:

- **`toSectionForm(sectionKey, section, formMode)`** — wraps the section as a one-section topology
  (`preprocessSection`) and keeps both shapes the stages take: `{ sectionKey, sections, schema }`.
- **`getSectionFormDefaults`** — create defaults (`getDefaultValues`).
- **`getSectionFormValues(form, saved)`** — edit values: saved values over the defaults, then the
  fields the schema owns in the form's shape (`extractInstanceValues`, e.g. a map → rows). A map
  or a list the saved object lacks keeps its default like any other field, or else the empty row
  the defaults hold for it.
  Saved keys the schema doesn't own are kept, so a save doesn't drop them. The destination modal
  reads with it; the Instance's monitoring entries editor still loads saved entries as they are
  (see [Known Limitations](../../ui-generator/known-limitations.md#maps-and-lists)).
- **`getSectionFormZodSchema`** — `buildSectionZodSchema` for the section.
- **`postprocessSectionForm`** — `postprocessSchemaData` for the section.

## Section forms

**Files:** `utils/section-form/`

A section form is one section rendered on its own rather than as a step of a provider topology,
such as a monitoring class's destination or credentials form. It runs the same stages on the
section wrapped as a one-topology schema.

- **`toSectionForm(sectionKey, section, { formMode, overrides, contract })`**: preprocess for the
  mode, then `applyFieldOverrides` (see Field overrides), so a consumer override wins over the
  schema's `modes`. The form keeps its mode; the zod schema is built for it.
- **`getSectionFormDefaults(form)`**: the values of a new object.
- **`getSectionFormValues(form, saved)`**: the values to edit a saved object with. The saved values
  are read by `extractInstanceValues`, the way the fields show them: a badge stripped, a quantity in
  the field's unit, a toggleable group on when it holds a value. They are laid over the defaults.
- **`getSectionFormZodSchema(form)`**: `buildSectionZodSchema` plus the contract check below.
- **`postprocessSectionForm(form, values, saved?)`**: `postprocessSchemaData` for the section. With
  `saved`, a quantity left as saved is sent the way it was saved.
- **`getSectionFormUpdate(form, values, saved)`**: what an edit sends. It starts from the saved
  object. The fields the form owns get the form's values; one left empty, or in a switched-off
  group, is removed. Everything else stays as saved, empty values included.

### Contract

The API checks one object of the form against an OpenAPI v3 schema. For example, a class's
parameters schema checks the object at `parameters`. A `contract: { path, schema }` makes the form
check it before saving. Each field writing under `path` is checked against what the schema asks at
its path (`utils/openapi-constraints/`):

| Keyword                   | Checked                                                                                                                         |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| `required`                | when every object on the way requires the next key                                                                              |
| `pattern`                 | in JavaScript's Unicode mode, an escaped punctuation character read as itself (`\_` is `_`), as the server's Go regexp reads it |
| `minLength` / `maxLength` | in characters (code points), as the API counts them                                                                             |
| `enum`                    | the value is one of the listed                                                                                                  |

Map entries are reached through `additionalProperties`. The check runs on the value the API gets.
A field showing `30` beside an `s` badge is checked as `30s`, and the issue is reported on the
field.

Left to the server:

- `anyOf` / `oneOf` / `allOf` and other keywords;
- a `pattern` only Go reads, such as one with `\z` or `[[:alpha:]]`;
- disabled and read-only fields and widgets, which the user can't fix in the form;
- fields in a switched-off group, which send nothing and aren't shown;
- what the schema requires that the form has no field for.

### Field overrides

**Files:** `utils/field-overrides/`

Runtime field behaviour comes from what the consumer knows, not from the schema. For example, the
disk size can't change when the storage class doesn't expand volumes, unless the volumes are smaller
than the spec asks for: the user may then go back to their size only. The consumer computes
`FieldOverrides` (`{ [path]: { disabled?, tooltip? } }`, keyed by the field's path, by the first one
when a field writes several). **`applyFieldOverrides(sections, overrides)`** merges them into the
fields' `fieldParams` of the preprocessed sections. Render internals never check paths
themselves. The section edit modal (`applyRuntimeOverrides`) and section forms (`overrides`) both
use it.

## Cross-cutting principles

1. **Single path pass** — `_normalized` is computed in preprocess and reused by validation / render /
   postprocess.
2. **Discrimination by `uiType`** — type-safe `fieldParams` / `validation` per field type.
3. **Mode-aware everywhere** — a single `FormMode` drives component / fieldParams / validation overrides.
4. **The schema is a public contract** (third-party provider schemas) → prop names are frozen pre-GA.
5. **Error isolation** — `ComponentErrorBoundary` around every render.
6. **Engine reuse** — the section edit modal and section forms use the same UIGenerator +
   `buildSectionZodSchema`.
7. **Shared path tokenizer** — `parsePath` / `formatPath` in `utils/object-path/object-path.ts`
   parse and stringify canonical schema/API paths. Dots separate segments; object keys containing
   dots or slashes use quoted bracket segments (for example,
   `resources.limits['nvidia.com/gpu']`). Unquoted bracket and array-index paths are unsupported.
   React Hook Form still has its own `stringToPath`, so schema paths are converted to RHF-safe form
   ids with `toFormId` when registering fields and building defaults / zod shapes.

   Before postprocessing decodes keys, topology scoping removes stale, unshared values in RHF
   form-id space using the existing shared/parent/child retention rules. Decoding then uses the
   selected topology's registered API paths plus explicitly registered foreign paths retained by
   those rules. It traverses only registered path segments: a registered leaf is opaque unless a
   separately registered retained descendant requires traversal. Arbitrary map keys and
   unregistered nested data are not recursively decoded. If conversion would overwrite an
   existing API key, postprocessing throws rather than silently replacing it. Calls without schema
   metadata do not infer encoded keys or heuristically decode arbitrary data.

## Modes — override matrix

Each `modes` object overrides only the properties of the object it belongs to.

| `modes` in…         | Overrides                                                                  | Status          |
| ------------------- | -------------------------------------------------------------------------- | --------------- |
| `component.modes`   | `uiType` (e.g. `edit → hidden`)                                            | implemented     |
| `fieldParams.modes` | `disabled`, `readOnly`, `label`, `helperText`, `defaultValue`, `autoFocus` | implemented     |
| `validation.modes`  | any validation field + `inheritShared`                                     | implemented     |
| `group.modes`       | `hidden` / `disabled` at the group level                                   | planned (#3080) |

The `fieldParams.modes` of a `map` or a `list` field also take `disableAdd` and `disableRemove`
(`RowsFieldParams`), which no other field type has.

```yaml
components:
  dbName:
    uiType: text
    path: metadata.name
    modes:
      restore:
        uiType: hidden
    fieldParams:
      label: Database name
      modes:
        edit:
          disabled: true
```

## Key files

| Area                       | File                                                        |
| -------------------------- | ----------------------------------------------------------- |
| Types                      | `ui-generator.types.ts`                                     |
| Main component             | `ui-generator.tsx`                                          |
| Context                    | `ui-generator-context.tsx`                                  |
| Preprocess                 | `utils/preprocess/preprocess-schema.ts`                     |
| Mode overrides             | `utils/preprocess/apply-mode-overrides.ts`                  |
| Zod builder                | `utils/schema-builder/build-zod-schema.ts`                  |
| Section Zod                | `utils/schema-builder/build-section-zod-schema.ts`          |
| CEL validation             | `utils/schema-builder/cel-validation/`                      |
| Defaults                   | `utils/default-values/`                                     |
| Instance values            | `utils/default-values/extract-instance-values.ts`           |
| Field codecs (form ↔ API) | `utils/field-codecs/`                                       |
| Quantity read / write      | `utils/quantity/`                                           |
| Section editability        | `utils/section-editable/is-section-editable.ts`             |
| Renderer                   | `utils/component-renderer/render-component.tsx`             |
| UI component mapper        | `ui-component/`                                             |
| Postprocess                | `utils/postprocess/postprocess-schema.ts`                   |
| Schema walker              | `utils/schema-walker/schema-walker.ts`                      |
| Toggleable groups          | `utils/toggleable/toggleable.ts`                            |
| Toggleable validation      | `utils/schema-builder/apply-toggleable-validation.ts`       |
| Section edit merge         | `utils/postprocess/merge-section-edit.ts`                   |
| Section forms              | `utils/section-form/section-form.ts`                        |
| Field overrides            | `utils/field-overrides/field-overrides.ts`                  |
| OpenAPI constraints        | `utils/openapi-constraints/openapi-constraints.ts`          |
| Rows fields (shared)       | `utils/rows-field/`                                         |
| Map field (rows, map)      | `utils/map-field/`                                          |
| List field (rows, list)    | `utils/list-field/`                                         |
| Map and list render        | `rows-field/rows-field.tsx`                                 |
| Topology scope             | `utils/topology-scope/topology-scope.ts`                    |
| Object path                | `utils/object-path/object-path.ts`                          |
| API provider registry      | `api-providers/registry.ts`                                 |
| API provider registrations | `api-providers/providers.ts`                                |
| DataSourceField            | `api-providers/data-source-field/data-source-field.tsx`     |
| DataSourcePrefetcher       | `api-providers/data-source-prefetcher.tsx`                  |
| SecretNamespaceSync        | `secret-field/secret-namespace-sync.tsx`                    |
| Error boundary             | `component-error-boundary/component-error-boundary.tsx`     |
| Storage classes provider   | `api-providers/storage-classes/useStorageClassesOptions.ts` |

## Metadata

- Owner: UI
- Status: current
- Last updated: 2026-12-30
