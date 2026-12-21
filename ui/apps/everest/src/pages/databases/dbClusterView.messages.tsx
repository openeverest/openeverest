// everest
// Copyright (C) 2023 Percona LLC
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

import { InstanceTone } from 'shared-types/instance.types';

export const Messages = {
  authorizationUnavailable:
    "Couldn't verify instance access. Please try again.",
  authorizationPartiallyUnavailable:
    "Some namespaces couldn't be checked for access. The available data is still shown.",
  noAccess:
    "You don't have access to instances in any namespace. Ask your administrator for access.",
  createDatabase: 'Create',
  loadError: "Couldn't load instances.",
  partialLoadError: "Some instances couldn't be loaded.",
  refreshError: "Couldn't refresh instances.",
  retry: 'Retry',
  statusFilter: {
    error: 'Error',
    attention: 'Warning',
    unknown: 'Unknown',
    progress: 'In progress',
    stopped: 'Stopped',
    deleting: 'Deleting',
    ok: 'OK',
  } satisfies Record<InstanceTone, string>,
  statusProvider: {
    up: 'Up',
    down: 'Down',
    initializing: 'Initializing',
    pausing: 'Pausing',
    stopping: 'Stopping',
    paused: 'Paused',
    restoring: 'Restoring',
    deleting: 'Deleting',
    resizingVolumes: 'Resizing volumes',
    creating: 'Creating',
    upgrading: 'Upgrading',
    importing: 'Importing',
    importFailed: 'Import Failed',
  },
  lastBackup: {
    warningTooltip: 'Check your backups page for more info',
    inactive: 'Inactive',
    scheduled: 'Scheduled',
    pending: 'Pending',
    notStarted: 'Not Started',
    seconds: 'sec',
    minutes: 'min',
    hours: 'h',
    days: 'd',
    ago: 'ago',
  },
  expandedRow: {
    connection: 'Connection',
    dbClusterParams: 'DB Cluster parameters',
    k8sCluster: 'K8s Cluster Name',
    cpu: 'CPU',
    memory: 'Memory',
    disk: 'Disk',
    externalAccess: 'External Access',
    monitoring: 'Monitoring',
    enabled: 'Enabled',
    disabled: 'Disabled',
    shardingStatus: 'Status',
    sharding: 'Sharding',
    nrOfShards: 'Nº shards',
    configServers: 'Config servers',
  },
  dbCluster: {
    noData:
      'You currently do not have any instances. Create one to get started.',
  },
  responseMessages: {
    restart: 'The database is being restarted',
    resume: 'The database is being resumed',
    pause: 'The database is being suspended',
  },
};
