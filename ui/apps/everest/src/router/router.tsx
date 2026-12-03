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

import { Navigate, createBrowserRouter } from 'react-router-dom';
import ProtectedRoute from 'components/protected-route/ProtectedRoute';
import { Main } from 'components/main/Main';
import PluginHost from 'components/plugin-host/PluginHost';
import PluginTabHost from 'components/plugin-host/PluginTabHost';
import PluginSettingsHost from 'components/plugin-host/PluginSettingsHost';
import { DBClusterDetailsTabs } from 'pages/db-cluster-details/db-cluster-details.types';
import { SettingsTabs } from 'pages/settings/settings.types';
import { DbInstanceContextProvider } from 'pages/db-cluster-details/dbCluster.context';
import {
  Backups,
  InstanceOverview,
  // Components,
  DatabasePage,
  DatabaseImportPage,
  DbDetails,
  DbClusterView,
  // LoadBalancerConfigDetails,
  // LoadBalancerConfiguration,
  Login,
  LoginCallbackLoader,
  Logout,
  // Logs,
  MonitoringDestinations,
  NamespaceDetails,
  Namespaces,
  NoMatch,
  // Policies,
  // PoliciesList,
  // PolicyDetails,
  // Restores,
  Restores,
  Settings,
  // SettingsPoliciesRouter,
  // SplitHorizon,
  StorageLocations,
  Clusters,
  UIGeneratorBuilder,
} from './router-lazy-pages';
import { withSuspense } from './router-suspense';

const router = createBrowserRouter([
  {
    path: 'login',
    element: withSuspense(<Login />),
  },
  {
    path: '/login-callback',
    element: withSuspense(<LoginCallbackLoader />),
  },
  {
    path: '/logout',
    element: withSuspense(<Logout />),
  },
  {
    path: '/',
    element: (
      <ProtectedRoute>
        <Main />
      </ProtectedRoute>
    ),
    children: [
      {
        path: 'databases',
        element: withSuspense(<DbClusterView />),
      },
      {
        path: 'databases/new',
        element: withSuspense(<DatabasePage />),
      },
      {
        path: 'databases/import',
        element: withSuspense(<DatabaseImportPage />),
      },
      {
        path: 'databases/:namespace/:instanceName',
        element: withSuspense(
          <DbInstanceContextProvider>
            <DbDetails />
          </DbInstanceContextProvider>
        ),
        children: [
          {
            index: true,
            element: <Navigate to={DBClusterDetailsTabs.overview} replace />,
          },
          {
            path: DBClusterDetailsTabs.backups,
            element: withSuspense(<Backups />),
          },
          {
            path: DBClusterDetailsTabs.overview,
            element: withSuspense(<InstanceOverview />),
          },
          // {
          //   path: DBClusterDetailsTabs.components,
          //   element: withSuspense(<Components />),
          // },
          {
            path: DBClusterDetailsTabs.restores,
            element: withSuspense(<Restores />),
          },
          // {
          //   path: DBClusterDetailsTabs.logs,
          //   element: withSuspense(<Logs />),
          // },
          // Catch-all for plugin-contributed clusterDetailTab extensions.
          {
            path: ':tabs',
            element: <PluginTabHost />,
          },
        ],
      },
      {
        index: true,
        element: <Navigate to="/databases" replace />,
      },
      {
        path: 'settings',
        element: withSuspense(<Settings />),
        children: [
          {
            path: SettingsTabs.storageLocations,
            element: withSuspense(<StorageLocations />),
          },
          {
            path: SettingsTabs.monitoringDestinations,
            element: withSuspense(<MonitoringDestinations />),
          },
          {
            path: SettingsTabs.namespaces,
            element: withSuspense(<Namespaces />),
          },
          {
            path: SettingsTabs.clusters,
            element: withSuspense(<Clusters />),
          },
          // {
          //   path: SettingsTabs.policies,
          //   element: withSuspense(<Policies />),
          // },
          // Catch-all for plugin-contributed settingsPanel extensions.
          {
            path: ':tabs',
            element: <PluginSettingsHost />,
          },
        ],
      },
      {
        path: 'plugin-developer',
        element: withSuspense(<UIGeneratorBuilder />),
      },
      // {
      //   path: '/settings/policies/details',
      //   element: withSuspense(<SettingsPoliciesRouter />),
      //   children: [
      //     {
      //       path: 'pod-scheduling',
      //       element: withSuspense(<PoliciesList />),
      //     },
      //     {
      //       path: 'pod-scheduling/:name',
      //       element: withSuspense(<PolicyDetails />),
      //     },
      //     {
      //       path: 'load-balancer-configuration',
      //       element: withSuspense(<LoadBalancerConfiguration />),
      //     },
      //     {
      //       path: 'load-balancer-configuration/:configName',
      //       element: withSuspense(<LoadBalancerConfigDetails />),
      //     },
      //     {
      //       path: 'split-horizon',
      //       element: withSuspense(<SplitHorizon />),
      //     },
      //     {
      //       index: true,
      //       element: <Navigate to="pod-scheduling" replace />,
      //     },
      //   ],
      // },
      {
        path: '/settings/namespaces/:namespace',
        element: withSuspense(<NamespaceDetails />),
      },
      {
        path: 'plugins/:pluginName/*',
        element: <PluginHost />,
      },
      {
        path: '*',
        element: withSuspense(<NoMatch />),
      },
    ],
  },
]);

export default router;
