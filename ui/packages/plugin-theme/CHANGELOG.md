# Changelog

## 0.2.0

Requires an OpenEverest host that publishes the `--openeverest-*` design
tokens: a release later than v2.0.0-alpha.2. Earlier hosts publish the tokens
under an `everest` prefix, so on them every token falls back to its MUI
default; keep 0.1.x for those hosts.

- Reads the host's design tokens as `--openeverest-*` CSS variables, renamed
  from the `everest` prefix.
- Follows the host's mode through `data-openeverest-color-scheme` on `<html>`,
  renamed from `data-everest-color-scheme`.

Upgrading from 0.1.x needs no code changes. Plugin CSS that reads the variables
directly must use the new names.
