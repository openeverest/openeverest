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

export const Messages = {
  titles: {
    dbDetails: 'Instance details',
    basicInformation: 'Basic Information',
    connectionDetails: 'Connection Details',
    monitoring: 'Monitoring',
    advancedConfiguration: 'Advanced configuration',
    resources: 'Resources',
    backups: 'Backups & PITR',
    started: 'Started',
    finished: 'Finished',
    schedules: 'Schedules',
    pitr: 'Point-in-time Recovery (PITR)',
    editMonitoring: 'Edit Monitoring',
    noData: 'You currently do not have any backups. Create one to get started.',
    createScheduleToEnable: 'Create a schedule first to enable PITR.',
    default: 'Default',
    custom: 'Custom',
    noPitr:
      'Create an on-demand backup or backup schedule first to enable PITR.',
    scheduleExists:
      'Point-in-Time Recovery (PITR) is automatically enabled when a backup or backup schedule is created.',
    onDemandBackupExists:
      'PITR is enabled for all on-demand and scheduled backups and is stored in the same location as scheduled backups.',
  },
  actions: {
    edit: 'Edit',
    expand: 'Expand',
    collapse: 'Collapse',
    upgrade: 'Upgrade',
    details: 'Details',
    seeOtherBackups: (count: number) =>
      `See other ${count} backup${count === 1 ? '' : 's'}`,
  },
  fields: {
    type: 'Type',
    name: 'Name',
    namespace: 'Namespace',
    version: 'Version',
    host: 'Host',
    port: 'Port',
    username: 'Username',
    password: 'Password',
    connectionUrl: 'Connection URL',
    status: 'Status',
    externalAccess: 'Ext.access',
    parameters: 'Parameters',
    enabled: 'Enabled',
    disabled: 'Disabled',
    noSchedules: '0 active schedules',
    shards: 'Nº of shards',
    configServers: 'Config servers',
    cpu: 'CPU',
    disk: 'Disk',
    requestedSize: (current: string, requested: string) =>
      `${current}, ${requested} requested`,
    memory: 'Memory',
    backupStorages: 'Backup\u00A0storage',
    backupStoragesPlural: 'Backup\u00A0storages',
    storageClass: 'Storage class',
    podSchedulingPolicy: 'Pod scheduling policy',
    exposureMethod: 'Exposure Method',
    loadBalancerConfig: 'Load balancer config',
    splitHorizonDNS: 'Split-Horizon DNS',
  },
};
