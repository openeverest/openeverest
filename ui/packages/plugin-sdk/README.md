# @openeverest/plugin-sdk

TypeScript types and the `register` contract for OpenEverest plugin frontends.
The package has no runtime code; install it as a dev dependency.

```sh
npm install -D @openeverest/plugin-sdk
```

## Entry point

A plugin frontend is a single ES module whose default export is a
`PluginRegisterFn`. The host imports it and calls it with a `PluginApi`:

```tsx
import type { PluginRegisterFn } from '@openeverest/plugin-sdk';
import { QueryTab } from './query-tab';

const register: PluginRegisterFn = (api) => {
  api.registerExtension({
    type: 'clusterDetailTab',
    label: 'Query',
    path: 'query',
    providers: ['provider-percona-postgresql'],
    component: QueryTab,
  });
};

export default register;
```

## `PluginApi`

| Member | Description |
|---|---|
| `registerExtension(extension)` | Adds a UI contribution: `route`, `sidebarItem`, `clusterDetailTab`, `clusterAction`, `clusterCard`, `globalDashboardWidget`, `settingsPanel`, `instanceCreateFormSection`, `instanceEditFormSection`. |
| `fetch(path, init?)` | Authenticated call to the plugin's own backend through the host proxy. |
| `basePath` | The proxy path the plugin is served under. Only files declared on the `Plugin` CR can be loaded from it by `<img>`, `<link>` or `import()`; see [Loading assets](#loading-assets). |
| `cssNonce` | CSP nonce for `<style>` tags; pass it to `PluginThemeProvider` from `@openeverest/plugin-theme`. |
| `hostVersion` | Host version, `"dev"` when unknown. |
| `uiContractVersion` | The shared React major, e.g. `"18"`. |
| `React` | The host React, for plugins built without a bundler. |

`cssNonce`, `hostVersion` and `uiContractVersion` are new in 0.4.0 and require
an OpenEverest host v2.0.0-dev.4 or later.

## Loading assets

The host serves a plugin file without a login only if the `Plugin` CR declares
it: the frontend bundle, `spec.icon` and the extension-point icons. Those can be
used as `${api.basePath}/<file>` in `<img>`, `<link>` and `import()`.

Any other path under `basePath` needs the session token, which only `api.fetch`
sends. A plain `<img src="${api.basePath}/other.png">` gets a 401. Load such a
file with `api.fetch` and inline it as a `data:` URI. The host CSP allows
`data:` for images but not `blob:`, so don't use `URL.createObjectURL`.

```ts
async function loadImage(api: PluginApi, path: string): Promise<string> {
  const response = await api.fetch(path); // path starts with "/"
  const blob = await response.blob();
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}

// <img src={await loadImage(api, '/api/icon/abc')} />
```

For CSS, fetch the text and render it in `<style nonce={api.cssNonce}>`. A file
that must be loaded with `import()` has to be declared on the `Plugin` CR or
bundled into the plugin.

## Building a plugin

Keep `react`, `react-dom` and `react/jsx-runtime` external: the host import map
resolves them to its own React. Bundle everything else, including your UI
library. For a native look with MUI, use
[`@openeverest/plugin-theme`](https://www.npmjs.com/package/@openeverest/plugin-theme).

Bundle requirements, the host CSP and compatibility ranges are described in the
[plugin architecture spec](https://github.com/openeverest/specs/blob/main/specs/003-generic-plugins.md)
(§8.1, §9).
