# uischema

`Validate(Input{UISchema: ...})` checks a provider UI schema (`Provider.spec.uiSchema`: topology name → `{sections: {<key>: {components: ...}}}`) and returns the map and list fields and the toggleable groups the UI will not render as the author declared them, the CEL rules that fail while such a group is switched off, and the parts of a schema the UI ignores. `provider-sdk generate` rejects a schema with any issue.

The UI applies the same rules at runtime, in `preprocessSchema` (`ui/apps/everest/src/components/ui-generator/utils/preprocess/`): first `stripEngineKeys` (`utils/preprocess/strip-engine-keys.ts`), then `resolveRowsFields` (`utils/rows-field/`), then `resolveToggleable` (`utils/toggleable/toggleable.ts`), with `lintRowsFields` (`utils/rows-field/lint-rows-fields.ts`), `lintGroupModes` (`utils/group-modes/lint-group-modes.ts`) and `findUnguardedCelReferences` as dev-time warnings. A map and a list are the two fields the UI edits as rows, so both sides check them with the same code: here `rowsKind` (`rowsfield.go`) holds what differs. Every file in [testdata/](testdata) is a shared set of cases both implementations are tested against: `validate_test.go` here and `utils/preprocess/preprocess-shared-cases.test.ts` in the UI. CI runs both suites when a file there changes.

## Definitions

Rules are evaluated per topology `T`.

- **Container.** An item with `uiType ∈ {group, hidden}`. It is walked if it has a `components` map and skipped otherwise. So a `hidden` field writes nothing.
- **Field.** Any other item that has a `uiType` key. An item without `uiType` writes nothing.
- **paths(f)**, the API paths a field `f` writes:
  - `path` is a non-empty string `s` → `{s}`
  - `path` is a list → the set of its non-empty string entries (duplicates collapse)
  - otherwise → `∅`

  Not covered: a marker widget (`uiType: widget` without `path`, e.g. `podSchedulingPolicy`) writes paths the UI resolves from the Provider at runtime, so `Validate` sees `∅` for it. A toggleable holding only such widgets is reported as `toggleable-no-fields`, and overlaps through widget paths are not detected.
- **Fields(C)**, all fields under a components map `C`, found by walking every container recursively. For the group and CEL rules it leaves out the fields a [map rule](#map-rules) or a [list rule](#list-rules) drops: the UI doesn't render them, so they write nothing.
- **P(g)**, the paths of group `g`: the multiset `⋃ paths(f)` over `f ∈ Fields(g.components)`.
- **usage_T(p)**: the number of fields `f` in all sections of `T` with `p ∈ paths(f)`.
- **own_g(p)**: the number of fields `f ∈ Fields(g.components)` with `p ∈ paths(f)`.
- **Candidate.** An item with `uiType = group` and `groupType = toggleable`. A `hidden` container is never a candidate.
- **Key path.** The section key followed by the group keys, joined with `.`, for example `advanced.monitoring`. A field's key path ends with its own key, for example `advanced.labels`.
- **Overlap.** Paths `p` and `q` overlap when `p = q`, or one starts with the other followed by `.`: `spec.labels` overlaps `spec.labels` and `spec.labels.team`, but not `spec.labelsMode`.

## Map rules

They run first, together with the [list rules](#list-rules), on every field `m` with `uiType = map`:

| # | Rule | Condition |
|---|------|-----------|
| 1 | `map-unsupported` | `m.itemTemplate` is not a key/value row: an item with `uiType = group`, with `groupType = line` or no `groupType` key, whose `components` hold exactly two items, one with `uiType = text` and `path = key` and one with `uiType = text` and `path = value`, neither having a `components` key |
| 2 | `map-missing-path` | `paths(m)` has no path |
| 3 | `map-multi-path` | `paths(m)` has more than one path |
| 4 | `map-overlap` | another field `f` (any field but `m` that the unsupported/missing/multi-path map and list rules didn't match, in any section of `T`) has a path in `paths(f)` that overlaps a path in `paths(m)` |
| — | *(rendered)* | none of the above |

**Effect.** The UI drops every map field that matched a rule, like an unknown `uiType`: it is neither rendered nor sent, and an edit keeps its saved value.

**Why.** Only a row of a text key and a text value is implemented; a typed value, more fields, nested groups and other layouts are planned (rule 1). The two fields are told apart by `path`, so their names are free. An edit reads a map from its first path and would leave the others drifting (rule 2). A map field writes its whole value, so a field writing its path, a path inside it or a path it sits in would clash with it (rule 3).

**Consequences:**

- Two map fields that overlap both match rule 3, whatever their order.
- A field matching rule 1 or 2 writes nothing, so it never makes another map field overlap.

## List rules

They run with the map rules, on every field `l` with `uiType = list`:

| # | Rule | Condition |
|---|------|-----------|
| 1 | `list-unsupported` | `l.itemTemplate` is not one `text`, `number`, or static single `select` input without `components`, `path` or `id`. A select must declare non-empty `options` with non-empty string labels and unique non-empty string values, no `optionsPath` / `optionsPathConfig`, and no `multiple: true`. |
| 2 | `list-missing-path` | `paths(l)` has no path |
| 3 | `list-multi-path` | `paths(l)` has more than one path |
| 4 | `list-overlap` | another field `f` (any field but `l` that the unsupported/missing/multi-path map and list rules didn't match, in any section of `T`) has a path in `paths(f)` that overlaps a path in `paths(l)` |
| — | *(rendered)* | none of the above |

**Effect.** The UI drops every list field that matched a rule, like an unknown `uiType`: it is neither rendered nor sent, and an edit keeps its saved value.

**Why.** The item is the scalar entry itself, so it has no `path` or `id` of its own. Object and nested list items are not implemented (rule 1). An edit reads a list from its first path and would leave the others drifting (rule 2). A list field writes its whole value, so a field writing its path, a path inside it or a path it sits in would clash with it (rule 3).

**Consequences:**

- Two list fields that overlap both match rule 3, whatever their order. So do a map field and a list field that overlap: the map matches `map-overlap`, the list `list-overlap`.
- A field matching rule 1 or 2 writes nothing, so it never makes another list or map field overlap.

## Group rules

Groups are walked top-down, carrying a flag `inside`. The flag is `false` at the top of each section.

A candidate `g` gets the first rule that matches:

| # | Rule | Condition |
|---|------|-----------|
| 1 | `toggleable-unsafe-key` | some key on the key path of `g` does not match `^[A-Za-z0-9_-]+$` |
| 2 | `toggleable-no-fields` | `P(g) = ∅` |
| 3 | `toggleable-nested` | `inside = true` |
| 4 | `toggleable-overlap` | there is a path `p ∈ P(g)` with `usage_T(p) > own_g(p)` |
| — | *(valid toggleable)* | none of the above |

How the `inside` flag passes to children:

| Group | Children are walked with |
|-------|--------------------------|
| Valid toggleable | `inside = true` |
| Candidate that matched a rule | the parent's `inside` value, unchanged |
| Any other container | the parent's `inside` value, unchanged |

**Effect.** Every group that matched a rule renders as `groupType: bordered`. Its fields are always visible, always validated and always sent.

**Why.** The keys name the group's form-only switch (rule 1). Switching a toggleable off deletes every `p ∈ P(g)` from the payload. So a toggleable must own its paths exclusively (rule 4), must have something to delete (rule 2), and must not sit inside another active toggleable (rule 3).

**Consequences:**

- Two toggleables that share a path both match rule 4, whatever their order.
- Two fields inside the same group that write the same path do not overlap each other.
- A toggleable inside a group that matched a rule is judged as if that outer group were plain.

## Map option rules

They run on every map field `m` the UI renders (no [map rule](#map-rules) matched it). Each matching rule gives one issue, in this order:

| Rule | Condition |
|------|-----------|
| `map-ignored-option` | `m` sets an option the UI ignores: `regex` or `unique` in `m.validation` or in one of its `modes.<mode>` branches; `modes` on `m.itemTemplate`; or, for a row field `r = m.itemTemplate.components.<name>`: a non-empty `celExpressions` in `r.validation` or its mode branches; `defaultValue`, `badge` or `badgeToApi` in `r.fieldParams`; `defaultValue` in `r.fieldParams.modes.<mode>`; or `dataSource` or `modes` on `r`. An option counts as set when its key is present. |
| `map-invalid-default` | `m.fieldParams.defaultValue`, or `m.fieldParams.modes.<mode>.defaultValue`, is present and is not a map whose values are all strings |
| `map-invalid-limits` | in a form mode's validation, `min` or `max` is present and is not a whole number of 0 or more, or both are and `min > max`. A mode's validation is `m.validation` without `modes`, with `modes.<mode>` over it unless that branch sets `inheritShared: false`; `m.validation` itself is checked too. |
| `map-unsatisfiable-limits` | in a form mode `M ∈ {new, import}` that neither hides `m` (`m.modes.M.uiType = hidden`) nor disables it, the form starts from a `defaultValue` it can never bring within the limits, see [Limits no form can meet](#limits-no-form-can-meet) |

**Effect.** The UI renders the field and ignores the option (`map-ignored-option`), starts the field empty (`map-invalid-default`), applies limits no map meets (`map-invalid-limits`), or shows a form that can never be submitted (`map-unsatisfiable-limits`).

**Why.** None of the ignored options is supported yet: a row starts empty and writes only its key and value, takes no options from an API, is the same field in every form mode, and a rule set on a row's field has no row to read yet (a rule on the map or on another field can read the map). Group `modes` on `itemTemplate` are ignored because the form draws the map as rows with Add/Remove, not as a group: hiding the row would leave those actions, and disabling it would not lock them. Hide or disable the map field itself, or lock a row field with `fieldParams.modes`. `unique` has nothing to check: a map holds a key once. A default that isn't a map of strings would be written back as text. Limits that clash block every save.

### Limits no form can meet

The rule is the same for a map and a list (`map-unsatisfiable-limits`, `list-unsatisfiable-limits`). It reports only what is certain, so it looks at the form modes whose form starts from the schema's `defaultValue`: `new` (a new instance) and `import` (one imported from a backup). An `edit` and a `restore` start from a saved instance, which may hold any entries, so they are never reported.

A `new` form can also be filled from a preset, and an instance created from a preset is sent as the preset holds it, unchecked by the form. The rule doesn't take that into account: with no preset picked the form starts from the `defaultValue` and can never be submitted, which is reason enough to reject the schema.

For a field `f` and a mode `M ∈ {new, import}`:

- **params_M(f)**: `f.fieldParams` without `modes`, with `f.fieldParams.modes.M` over it.
- **rules_M(f)**: `f.validation` without `modes`, with `f.validation.modes.M` over it unless that branch sets `inheritShared: false`.
- **n**: the number of entries of `params_M(f).defaultValue` when it is in the shape the field writes, else 0. An entry the form reads as an empty row is not counted: a map entry whose key and value are both `""`, a list entry that is `""`.
- **needed**: the larger of 1 when `rules_M(f).required = true` and of `rules_M(f).min` when it is a whole number of 0 or more; 0 with neither.

`M` is skipped when `f.modes.M.uiType = hidden` or `params_M(f).disabled = true`: a hidden or disabled field skips its rules. Otherwise `f` gets the issue when, in the first such `M`:

- `params_M(f).disableAdd = true` and `n < needed`: no entry can be added, so the count is never met; or
- `params_M(f).disableRemove = true`, `rules_M(f).max` is a whole number of 0 or more and `max < n`: no entry can be removed.

A field in a toggleable group is reported too: the group could never be switched on.

## List option rules

They run on every list field `l` the UI renders (no [list rule](#list-rules) matched it). Each matching rule gives one issue, in this order:

| Rule | Condition |
|------|-----------|
| `list-ignored-option` | `l` sets an option the UI ignores: `regex` in `l.validation` or in one of its `modes.<mode>` branches; or, for the item `r = l.itemTemplate`: `required`, or a non-empty `celExpressions`, in `r.validation` or its mode branches; `defaultValue`, `badge` or `badgeToApi` in `r.fieldParams`; `defaultValue` in `r.fieldParams.modes.<mode>`; or `dataSource` or `modes` on `r`. An option counts as set when its key is present. |
| `list-invalid-default` | A collection or mode default is not an array of numbers for `number`, strings for `text`, or declared option values for a static `select`. The options cannot be changed in a mode override. |
| `list-invalid-limits` | in a form mode's validation, `min` or `max` is present and is not a whole number of 0 or more, or both are and `min > max`. A mode's validation is `l.validation` without `modes`, with `modes.<mode>` over it unless that branch sets `inheritShared: false`; `l.validation` itself is checked too. |
| `list-unsatisfiable-limits` | the same as `map-unsatisfiable-limits`, see [Limits no form can meet](#limits-no-form-can-meet) |

**Effect.** The UI renders the field and ignores the option (`list-ignored-option`), starts the field empty (`list-invalid-default`), applies limits no list meets (`list-invalid-limits`), or shows a form that can never be submitted (`list-unsatisfiable-limits`).

**Why.** The same as for a map: a row starts empty and writes only its entry, takes no options from an API, is the same field in every form mode, and a rule set on the item has no row to read yet (a rule on the list or on another field can read the list). `required` on the item has nothing to check: a row is an entry only once it holds a value. List defaults are not coerced across types. Limits that clash block every save. The item's own `min` and `max` constrain text length or numeric value rather than the entry count.

## Reserved key rule: `reserved-key`

A key starting with `_` on any item under `components` (a field, a container or an item without `uiType`), at any depth, or on the `itemTemplate` of a map or a list field and the items under its `components`, is reserved: the UI derives such keys itself (`_normalized`, `_row`, `_toggleable`, `_widgetTargets`, `_disabled`, `_renderOverrides`) and drops any a schema sets before reading it. One issue per item that sets at least one; `Field` is the item's key path, a group's included. An item template's key path is its field's followed by `itemTemplate`, e.g. `advanced.labels.itemTemplate.key` in a map and `advanced.args.itemTemplate` in a list.

## Group modes rules

`applyModeOverrides` reads three flags from a group's `modes` for the form's own mode only: `modes.<formMode>.hidden` and `modes.<formMode>.disabled` with a truthy check, and `modes.<formMode>.description` as a string that replaces the group's static `description` in that mode. Anything else a schema writes in `modes` is read by nothing and passes silently, so each of these rules reports one such mistake. They run on every group: an item with `uiType ∈ {group, hidden}` that has a `components` key. A map's `itemTemplate` is not one of them: group modes on it are ignored (`map-ignored-option`). A field's own `modes` (`modes.<mode>.uiType`, `fieldParams.modes`) is not a group's and is not checked.

Each rule gives one issue per group, whatever the number of offenders; `Field` is the key path of the group, e.g. `advanced.monitoring`. Issues of one group are in this order:

| Rule | Condition |
|------|-----------|
| `group-modes-not-a-map` | `modes` is present and is not a map, or a mode entry is present and is not a map (`restore: true` for `restore: {hidden: true}`; an empty `edit:` is `null`). A mode entry that is not a map has no flags, so the flag rules skip it; its mode name is still checked by `group-modes-unknown-mode` |
| `group-modes-unknown-mode` | a key of `modes` is not a form mode: `new`, `edit`, `restore` or `import` (`restor` is a typo) |
| `group-modes-unknown-flag` | a mode entry has a key other than `hidden`, `disabled` and `description` (`readOnly`, say) |
| `group-modes-invalid-flag` | `hidden` or `disabled` is present and is not a boolean, or `description` is present and is not a string. `"false"` is truthy for the boolean flags, so it hides (or disables) the group; `null` and `0` are falsy, so they silently do nothing |

**Effect.** None of these changes the rendering: the UI skips a mode it never visits, a flag it never reads and a value that is not a map, and treats a non-boolean as its truthiness.

**Why.** The mistake is invisible: the group renders, just not as the author meant, and nothing in the UI says so.

## CEL rule: `toggleable-cel-unguarded`

While a valid toggleable `g` is off, the UI evaluates CEL with every `p ∈ P(g)` removed. A CEL rule that reads `p` without checking it first then fails with a CEL error and blocks submit. Rules on fields inside `g` are skipped while it is off.

Definitions:

- **CEL(f)**: every `celExpr` in `f.validation.celExpressions` and in `f.validation.modes.<mode>.celExpressions` for every mode. Here `f` is any item that is not a container, so a map's or a list's own rules count, unless a map or list rule dropped the field.
- **refs(e)**: every match of `spec(\.\w+)+` in `e` that is not preceded by a word character or a dot. So `original.spec.x` (the saved object, which is never removed) does not count.
- **guards(e)**: every path `q` that appears as `has(q)` in `e`.

A field `f` that sits outside `g` (it is not in `Fields(g.components)`) gets one issue for `g` when:

> there is an expression `e ∈ CEL(f)`, a reference `r ∈ refs(e)` and a path `p ∈ P(g)` such that (`r = p` or `r` starts with `p.`) and `p ∉ guards(e)`.

Notes:

- Only `has()` on the exact path `p` counts. `has(spec.monitoring)` does not guard `spec.monitoring.interval`: the parent object can still be there when the field is gone.
- The check is textual. It does not follow the logic of the expression, so any `has(p)` anywhere in `e` counts as a guard.
- Groups that matched a group rule never switch off, so they are not checked.
- This rule does not change rendering. The group still works; only the CEL rule is wrong.

## Output

- One `Issue{Rule, Topology, Group, Field, Message}` per map or list field that matched a map or list rule or a map or list option rule and per item with a reserved key (`Group` is empty, `Field` is the key path), per group and group modes rule (`Group` is empty, `Field` is the key path of the group), per group that matched a group rule (`Field` is empty), and per (field, group) pair for `toggleable-cel-unguarded` (`Field` is the key path of the field carrying the CEL rule).
- Issues with the same topology, group and field keep the order the rules are listed in here.
- Issues are sorted by topology, then group key path, then field key path.
- `Message` is informational. Tests compare only `rule`, `topology`, `group` and `field`.

## Adding a case

Add an entry to `cases` in the file of the rule's family, e.g. `testdata/map.yaml`, `testdata/map-options.yaml`, `testdata/list.yaml`, `testdata/list-options.yaml`, `testdata/reserved.yaml`, `testdata/group-modes.yaml` or `testdata/toggleable.yaml`:

- `name`: a sentence describing the case;
- `uiSchema`: the input schema;
- `issues`: the expected list of `{rule, topology}` plus `group` for a group rule, `field` for a map or list rule, and both for `toggleable-cel-unguarded`, in the order above. Use `[]` when the schema is valid.

Both suites run every file in `testdata/`. A new rule family needs its UI outcome in `toUiOutcome` of `preprocess-shared-cases.test.ts`: for most rules the UI only shows what a rule does to the schema, not which rule it was. The map and list option rules, the reserved key rule and the group modes rules are the exception: the UI reports them by name (`lintRowsFields`, `stripEngineKeys`, `lintGroupModes`), so they are compared by name.
