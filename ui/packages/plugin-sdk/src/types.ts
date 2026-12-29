// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import type { ComponentType } from "react";

// ---------------------------------------------------------------------------
// Extension types — what a plugin can contribute to the host
// ---------------------------------------------------------------------------

/** A page route rendered inside the host shell at /plugins/<pluginName>/* */
export interface RouteExtension {
  type: "route";
  /** Human-readable label (used in breadcrumbs, page title, etc.) */
  label: string;
  /** The React component rendered for this route. Receives PluginRouteProps. */
  component: ComponentType<PluginRouteProps>;
}

/** A sidebar navigation item added to the host's drawer. */
export interface SidebarExtension {
  type: "sidebarItem";
  /** Text shown in the sidebar */
  label: string;
  /** Optional icon URL (absolute or relative path to a PNG/SVG image). */
  icon?: string;
}

/** An extra tab on the instance detail page. */
export interface ClusterDetailTabExtension {
  type: "clusterDetailTab";
  /** Tab label text. */
  label: string;
  /** URL-safe slug used as the tab route segment (e.g. "query" → /instances/:ns/:name/query). */
  path: string;
  /** The component rendered when the tab is active. Receives ClusterDetailTabProps. */
  component: ComponentType<ClusterDetailTabProps>;
  /**
   * Optional list of Provider names this tab applies to.
   * Values match `spec.providerRef.name` on the Instance CR, e.g.
   * `"percona-postgresql"`, `"percona-server-mongodb"`,
   * `"percona-xtradb-cluster"`. A Provider is named after its bare engine,
   * without the `provider-` prefix of its repository and chart.
   * When omitted (or empty) the tab is shown for all providers.
   *
   * @example providers: ["percona-postgresql"]  // PostgreSQL only
   * @example providers: ["percona-server-mongodb", "percona-xtradb-cluster"]  // MongoDB and MySQL only
   */
  providers?: string[];
}

/** A context-menu action in the databases table row. */
export interface ClusterActionExtension {
  type: "clusterAction";
  /** Action label text shown in the menu. */
  label: string;
  /** The component rendered when the action is triggered. Receives ClusterActionProps. */
  component: ComponentType<ClusterActionProps>;
  /**
   * Optional Provider filter. When set, the action is only shown for clusters
   * whose `spec.providerRef.name` matches one of the listed values.
   * Omit to show for all providers.
   */
  providers?: string[];
}

/** A widget card on the cluster overview page. */
export interface ClusterCardExtension {
  type: "clusterCard";
  /** Card title. */
  label: string;
  /** The component rendered inside the card. Receives ClusterCardProps. */
  component: ComponentType<ClusterCardProps>;
  /**
   * Optional Provider filter. When set, the card is only shown for clusters
   * whose `spec.providerRef.name` matches one of the listed values.
   * Omit to show for all providers.
   */
  providers?: string[];
}

/** A card on the home / dashboard page. */
export interface GlobalDashboardWidgetExtension {
  type: "globalDashboardWidget";
  /** Widget card title. */
  label: string;
  /** The component rendered inside the widget. Receives GlobalDashboardWidgetProps. */
  component: ComponentType<GlobalDashboardWidgetProps>;
}

/** An extra tab inside the Settings page. */
export interface SettingsPanelExtension {
  type: "settingsPanel";
  /** Tab label text. */
  label: string;
  /** URL-safe slug used as the settings tab route segment. */
  path: string;
  /** The component rendered when the tab is active. Receives SettingsPanelProps. */
  component: ComponentType<SettingsPanelProps>;
}

/**
 * A collapsible section in the create-instance wizard.
 * Lets infrastructure plugins collect configuration during instance creation.
 */
export interface InstanceCreateFormSectionExtension {
  type: "instanceCreateFormSection";
  /** Section heading label. */
  label: string;
  /** The component rendered inside the collapsible section. */
  component: ComponentType<InstanceCreateFormSectionProps>;
  /**
   * Optional Provider filter. When set, the section is only shown for
   * instances whose `spec.providerRef.name` matches one of the listed values.
   * Omit to show for all providers.
   */
  providers?: string[];
}

/**
 * A collapsible section in the edit-instance / instance detail page.
 * Lets infrastructure plugins expose configuration editing for existing instances.
 */
export interface InstanceEditFormSectionExtension {
  type: "instanceEditFormSection";
  /** Section heading label. */
  label: string;
  /** The component rendered inside the collapsible section. */
  component: ComponentType<InstanceEditFormSectionProps>;
  /**
   * Optional Provider filter. When set, the section is only shown for
   * instances whose `spec.providerRef.name` matches one of the listed values.
   * Omit to show for all providers.
   */
  providers?: string[];
}

/**
 * A catalog of providers that aren't installed yet, on one of the plugin's
 * pages. Unlike the other types, it is only declared on the Plugin CR, in
 * `spec.frontend.extensionPoints`, and never registered: the host reads it from
 * the plugin list without loading the plugin's bundle, and links to it from the
 * Instances page when no provider is installed. A catalog of anything else
 * would be a type of its own.
 *
 * @example
 * ```yaml
 * spec:
 *   frontend:
 *     extensionPoints:
 *       - type: route
 *       - type: providerCatalog
 *         label: Plugin Hub
 *         path: /providers
 * ```
 */
export interface ProviderCatalogExtensionPoint {
  type: "providerCatalog";
  /**
   * The catalog's name, e.g. "Plugin Hub". The host shows it inside its own
   * copy, such as a "Browse Plugin Hub" button, so give a name, not a
   * sentence or an action. Defaults to the plugin's display name.
   */
  label?: string;
  /**
   * Path of the catalog page relative to the plugin's page, which is
   * `/plugins/<pluginName>`: "/providers" links to
   * `/plugins/<pluginName>/providers`, and the plugin's route gets
   * "providers" as `subPath`. It must start with "/" and doesn't repeat the
   * plugin's name. Defaults to the plugin's page.
   */
  path?: string;
}

/** Union of all supported extension types. */
export type Extension =
  | RouteExtension
  | SidebarExtension
  | ClusterDetailTabExtension
  | ClusterActionExtension
  | ClusterCardExtension
  | GlobalDashboardWidgetExtension
  | SettingsPanelExtension
  | InstanceCreateFormSectionExtension
  | InstanceEditFormSectionExtension;

// ---------------------------------------------------------------------------
// Props passed to plugin-provided components
// ---------------------------------------------------------------------------

/** Props injected by the host into a plugin's route component. */
export interface PluginRouteProps {
  /** The registered name of the plugin (matches the Plugin CR name). */
  pluginName: string;
  /** The wildcard sub-path after /plugins/<pluginName>/. */
  subPath?: string;
}

/** Props injected into a clusterDetailTab component. */
export interface ClusterDetailTabProps {
  /** The Instance resource. */
  cluster: unknown;
  /** Kubernetes namespace the instance lives in. */
  namespace: string;
  /** Instance name. */
  instanceName: string;
}

/** Props injected into a clusterAction component. */
export interface ClusterActionProps {
  /** The Instance resource. */
  cluster: unknown;
  /** Kubernetes namespace. */
  namespace: string;
  /** Callback to close the action modal/popover. */
  onClose: () => void;
}

/** Props injected into a clusterCard component. */
export interface ClusterCardProps {
  /** The Instance resource. */
  cluster: unknown;
  /** Kubernetes namespace. */
  namespace: string;
}

/** Props injected into a globalDashboardWidget component. */
export interface GlobalDashboardWidgetProps {
  /** Namespaces the current user has access to. */
  namespaces: string[];
}

/** Props injected into a settingsPanel component. */
export interface SettingsPanelProps {
  /** Currently logged-in user identifier. */
  currentUser: string;
}

/** Props injected into an instanceCreateFormSection component. */
export interface InstanceCreateFormSectionProps {
  /** Current form state (read-only snapshot). */
  formValues: Record<string, unknown>;
  /** Callback to update the plugin's config section. */
  onChange: (config: Record<string, unknown>) => void;
  /** Target namespace for the instance. */
  namespace: string;
}

/** Props injected into an instanceEditFormSection component. */
export interface InstanceEditFormSectionProps {
  /** The existing instance resource. */
  instance: unknown;
  /** Current form state (read-only snapshot). */
  formValues: Record<string, unknown>;
  /** Callback to update the plugin's config section. */
  onChange: (config: Record<string, unknown>) => void;
  /** Namespace the instance lives in. */
  namespace: string;
}

// ---------------------------------------------------------------------------
// Plugin API — the object passed to register()
// ---------------------------------------------------------------------------

/** The API object provided to a plugin's register() function by the host. */
export interface PluginApi {
  /**
   * The host's React instance, the same one the host import map serves for
   * `import 'react'`. Useful for plugins built without a bundler; never bundle
   * your own React copy.
   */
  React: typeof import("react");

  /** Register a UI extension with the host. */
  registerExtension(extension: Extension): void;

  /**
   * Make an authenticated API call through the host's proxy to the plugin's
   * own backend. `path` is relative to the plugin and starts with `/`; the
   * host prefixes the current cluster and plugin
   * (`/v1/clusters/{cluster}/plugins/{pluginName}`) and attaches the auth
   * token, so plugins stay cluster-agnostic.
   */
  fetch(path: string, init?: RequestInit): Promise<Response>;

  /**
   * The proxy base the plugin is served under
   * (`/v1/clusters/{cluster}/plugins/{pluginName}`). Plugins should never
   * reconstruct this path themselves.
   *
   * Only files declared on the Plugin CR (the bundle, `spec.icon` and the
   * extension-point icons) are served without a login, so only those can be
   * used in `<img>`, `<link>` or `import()` as `${basePath}/<file>`. Any other
   * path under `basePath` needs the session token, which only `fetch` sends,
   * and answers 401 to a plain browser request. Load such files with `fetch`,
   * or inline them as a `data:` URI. The host CSP allows `data:` but not
   * `blob:` for images.
   */
  basePath: string;

  /**
   * CSP nonce for <style> tags the plugin injects (e.g. its Emotion cache).
   * Pass this to PluginThemeProvider from @openeverest/plugin-theme.
   */
  cssNonce: string;

  /**
   * Host application version (semver), or "dev" when unknown. This is the
   * API-compatibility axis, gated by `spec.compatibleHostVersions`.
   */
  hostVersion: string;

  /**
   * The host's shared React major — the UI contract a bundled-MUI plugin builds
   * against. The host enforces `spec.compatibleUiContractVersions` against this
   * at load time and rejects a plugin that declares an incompatible range.
   */
  uiContractVersion: string;
}

// ---------------------------------------------------------------------------
// Plugin entry point contract
// ---------------------------------------------------------------------------

/**
 * The function signature that a plugin module must export.
 * The host calls this after dynamically importing the plugin's bundle.
 *
 * @example
 * ```ts
 * import type { PluginRegisterFn, PluginApi } from '@openeverest/plugin-sdk';
 *
 * const register: PluginRegisterFn = (api) => {
 *   const React = api.React;
 *   const MyPage = () => React.createElement('h1', null, 'Hello!');
 *
 *   api.registerExtension({ type: 'sidebarItem', label: 'My Plugin' });
 *   api.registerExtension({ type: 'route', label: 'My Plugin', component: MyPage });
 * };
 *
 * export default register;
 * ```
 */
export type PluginRegisterFn = (api: PluginApi) => void;
