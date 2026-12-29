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

import { DbType } from '@openeverest/types';
import {
  DbCluster,
  DbClusterStatus,
  ProxyExposeType,
} from 'shared-types/dbCluster.types';
import { DbEngineType } from 'shared-types/dbEngines.types';
import {
  InstanceStatusDisplay,
  InstanceTone,
} from 'shared-types/instance.types';
import { InstanceMaintenance } from 'shared-types/instance-maintenance.types';
import { MAINTENANCE_AWAITING_APPROVAL_FILTER } from './DbClusterView.constants';
import { Instance } from 'shared-types/api.types';

export interface DbTypeIconProviderProps {
  dbType: DbEngineType | DbType;
}

export interface DbClusterTableElement {
  namespace: string;
  status: DbClusterStatus;
  dbType: DbEngineType;
  dbVersion: string;
  backupsEnabled: boolean;
  databaseName: string;
  cpu: string | number;
  memory: string | number;
  storage: string | number;
  proxyCpu: string | number;
  proxyMemory: string | number;
  nodes: number;
  proxies: number;
  hostName: string;
  port?: number;
  exposetype?: ProxyExposeType;
  raw: DbCluster;
}

export interface InstanceTableElement {
  namespace: string;
  instanceName: string;
  status: InstanceStatusDisplay;
  maintenance: InstanceMaintenance;
  provider: string;
  topologyType: string;
  raw: Instance;
}

// The status filter offers the tones and, beside them, maintenance that
// waits for approval: a held action leaves the tone as it is.
export type InstanceStatusFilterValue =
  | InstanceTone
  | typeof MAINTENANCE_AWAITING_APPROVAL_FILTER;
