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
    providers: ['percona-postgresql'],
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
  if (!response.ok) {
    throw new Error(`Failed to load ${path}: ${response.status}`);
  }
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

The `data:` URI keeps the response `Content-Type`. A PNG still renders when that
type is wrong, but an SVG renders only as `image/svg+xml`. A Go backend that
writes the bytes without setting the header gets `text/plain` or `text/xml` from
`http.DetectContentType`, and the image breaks.

For CSS, fetch the text and render it in `<style nonce={api.cssNonce}>`. An
image that CSS loads with `url(...)` is a plain browser request again, so a path
under `basePath` gets a 401 unless that image is inlined as a `data:` URI too.
A file that must be loaded with `import()` has to be declared on the `Plugin`
CR or bundled into the plugin.

## Declared extension points

`providerCatalog` (`ProviderCatalogExtensionPoint`) is declared on the
`Plugin` CR only and never passed to `registerExtension`. It points at a page
of the plugin that lists providers not installed yet. The host links to it
without loading the plugin's bundle, from the Instances page when no provider
is installed:

```yaml
spec:
  frontend:
    extensionPoints:
      - type: route
      - type: providerCatalog
        label: Plugin Hub   # a name: the host shows "Browse Plugin Hub"
        path: /providers    # relative to /plugins/<pluginName>
```

The link goes to `/plugins/<pluginName><path>`, so the plugin's `route`
component gets the path, without its leading `/`, as `subPath`. The path must
start with `/` and doesn't repeat the plugin's name; leave it out to link to
the plugin's page. Declare the
plugin's other extension types too: when `extensionPoints` is set, the host
registers only the types it lists.

## Contract names

Every name a plugin builds against, in one place. They follow the OpenEverest 2
naming rule and freeze at GA. They replace the `everest` names, such as
`--everest-*`, `data-everest-color-scheme` and `everestToken`, that hosts up to
v2.0.0-alpha.2 use: a plugin for those hosts keeps the old names, and
`@openeverest/plugin-theme` 0.1.x.

| What | Name | Where |
|---|---|---|
| Runtime global | `window.__OPENEVEREST_PLUGIN_RUNTIME__` | Holds the host's React, ReactDOM and JSX runtime. Plugins never read it: the host import map resolves `react`, `react-dom` and `react/jsx-runtime` to shims that do. |
| Design tokens | `--openeverest-*` CSS variables on `:root` | Palette, typography and radius. [`@openeverest/plugin-theme`](https://www.npmjs.com/package/@openeverest/plugin-theme) reads them and lists them. |
| Color scheme | `data-openeverest-color-scheme` on `<html>` | `light` or `dark`. |
| Token key | `localStorage['openeverestToken']` | The OpenEverest access token of an SSO session. A password session keeps its token in memory, so it's not there. |
| Delegated token header | `OpenEverest-Delegated-Token` | Carries the delegated user token on every request the plugin proxy forwards to the plugin's backend for a signed-in user. The proxy drops any header starting with `OpenEverest-`, `X-OpenEverest-`, `Everest-` or `X-Everest-` that the caller sent, and any the backend sends back. |
| Authorization revision header | `OpenEverest-Authz-Revision` | Set by the server on every authenticated response. A plugin backend can't send it. |
| Helm values | `openeverest.url`, `openeverest.namespace` | The plugin chart's values for the API server's URL and the namespace core runs in. |
| Environment variables | `OPENEVEREST_URL`, `OPENEVEREST_NAMESPACE`, `OPENEVEREST_TOKEN`, `OPENEVEREST_TOKEN_FILE`, `OPENEVEREST_CLUSTER_NAME` | What the plugin backend reads, filled from the Helm values. Never define a variable starting with `OPENEVEREST_SERVER_` or `OPENEVEREST_CONTROLLER_`: Kubernetes service links use those. |

The header and variable names are exported for Go in
[`api/contract`](https://github.com/openeverest/openeverest/tree/main/api/contract)
(`headers.go`, `env.go`), and
[`ENVIRONMENT.md`](https://github.com/openeverest/openeverest/blob/main/api/contract/ENVIRONMENT.md)
lists the whole variable vocabulary.

## Building a plugin

Keep `react`, `react-dom` and `react/jsx-runtime` external: the host import map
resolves them to its own React. Bundle everything else, including your UI
library. For a native look with MUI, use
[`@openeverest/plugin-theme`](https://www.npmjs.com/package/@openeverest/plugin-theme).

Bundle requirements, the host CSP and compatibility ranges are described in the
[plugin architecture spec](https://github.com/openeverest/specs/blob/main/specs/003-generic-plugins.md)
(§8.1, §9).
