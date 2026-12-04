# UI Generator — Known Limitations

Current gaps and unsupported cases. Check here before relying on a capability that is not
documented in the main [Readme](./Readme.md).

## Maps and lists

`uiType: map` (**Tech Preview**) edits a string map as key/value rows, see
[Map Field](components/map-field.md). Not supported yet:

- **Other rows:** an `itemTemplate` other than a group of a text key and a text value, e.g. a
  typed value, a third field or a map of objects. Both inputs are text, so the map writes
  strings. Such a map isn't rendered or sent, and an edit keeps its saved value. See
  [Not Supported Yet](components/map-field.md#not-supported-yet) for the whole list.
- **On a row's field:** `defaultValue` (a new row starts empty; the map's own `defaultValue` sets
  the initial entries), `celExpressions`, `dataSource` and component-level `modes`. The UI ignores
  them.
- **Lists:** `uiType: list` (strings or objects) is planned; until then it's an unknown `uiType`.
- **Several paths** on a map: an edit reads only the first, so such a map isn't rendered.
- **CEL on a row's key or value**, and `regex` on the map. The UI ignores them and
  `provider-sdk generate` rejects them. A rule on the map itself or on another field can read
  the map, see [Reading a Map Field](validation.md#reading-a-map-field).
- **A saved value that isn't a map of strings** (possible only where the API takes free-form
  `parameters`, e.g. written with kubectl): an edit reads it as rows, so saving the section writes
  a number or boolean back as a string (`3` → `"3"`), an object as `"[object Object]"`, and
  removes a value that isn't an object at all. Bind a map field only to a path whose API schema is
  a map of strings.
- **Backup class parameter forms** (backup schedules, on-demand backups, PITR): they don't write
  rows in the API shape. Use map fields in Instance schemas and monitoring class destination forms.
- **Monitoring entry parameters on edit:** the Instance's monitoring editor loads saved entries as
  they are, so a map field in a monitoring class's `instance` form shows no rows for a saved map and
  fails validation. Adding an entry works; only saved ones are affected.
- **Paths into an array:** a `path` like `storages.0.name` — in a reusable section **or** in a
  main topology schema — will **not** bind. Arrays such as `storages[]` and `schedules[]` are
  managed by a host React component via `useFieldArray`, which renders one element's relative
  section per index.
- **Older OpenEverest versions** don't know `uiType: map` and don't show the field; a saved value
  is kept on edit.

**Before adding map- or array-bound fields to a schema, discuss with the team.**

## CEL and Kubernetes qualified-name keys

Field `path` values may use bracket-quoted segments for keys that contain dots
(`resources.limits['nvidia.com/gpu']`). The form reads and writes those keys correctly.

CEL dependency extraction still only recognizes simple dotted identifiers
(`[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+`). A CEL expression that references a bracket-quoted
qualified key will not register that field as a dependency (it may only see the prefix before
the brackets). Prefer simple paths in CEL until this is extended.

## Toggleable group keys with special characters

Section and group keys for toggleable groups remain limited to letters, digits, `_` and `-`
until switch-name encoding is wired onto the shared path tokenizer — see
[#3221](https://github.com/openeverest/openeverest/issues/3221) and [groups.md](groups.md).
