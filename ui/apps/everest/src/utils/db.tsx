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

import { MongoIcon, MySqlIcon, PostgreSqlIcon } from '@openeverest/ui-lib';
import { DbType, ProxyType } from '@openeverest/types';
import {
  AffinityComponent,
  AffinityOperator,
  AffinityType,
  LABEL_SELECTOR_OPERATORS,
  NUMERIC_AFFINITY_OPERATORS,
} from 'shared-types/affinity.types';
import { capitalize } from '@mui/material';
import { Path, UseFormGetFieldState } from 'react-hook-form';

export const dbTypeToIcon = (dbType: DbType) => {
  switch (dbType) {
    case DbType.Mongo:
      return MongoIcon;
    case DbType.Mysql:
      return MySqlIcon;
    default:
      return PostgreSqlIcon;
  }
};

export const shortenOperatorName = (name: string) => {
  if (name.includes('postgresql')) {
    return 'postgresql';
  }

  if (name.includes('xtradb')) {
    return 'pxc';
  }

  if (name.includes('mongodb')) {
    return 'psmdb';
  }

  return name;
};

export const dbTypeToProxyType = (dbType: DbType): ProxyType => {
  switch (dbType) {
    case DbType.Mongo:
      return 'mongos';
    case DbType.Mysql:
      return 'haproxy';
    default:
      return 'pgbouncer';
  }
};

export const getProxyUnitNamesFromDbType = (
  dbType: DbType
): { singular: string; plural: string } => {
  switch (dbType) {
    case DbType.Postresql:
      return { singular: 'PG Bouncer', plural: 'PG Bouncers' };
    case DbType.Mongo:
      return { singular: 'router', plural: 'routers' };
    case DbType.Mysql:
    default:
      return { singular: 'proxy', plural: 'proxies' };
  }
};

export const getPreviewResourcesText = (
  type: 'CPU' | 'Memory' | 'Disk',
  parsedResource: number,
  sharding: boolean,
  measurementUnit: string,
  parsedShardNr?: number
) => {
  return Number.isNaN(parsedResource)
    ? ''
    : `${type} - ${sharding && parsedShardNr ? (parsedShardNr * parsedResource).toFixed(2) : parsedResource.toFixed(2)} ${measurementUnit}`;
};

export const someErrorInStateFields = <T extends Record<string, unknown>>(
  fieldStateGetter: UseFormGetFieldState<T>,
  fields: Path<T>[]
) => {
  return fields.some((field) => fieldStateGetter(field)?.error);
};

export const doesAffinityOperatorRequireValues = (
  operator: AffinityOperator
): boolean =>
  [
    AffinityOperator.In,
    AffinityOperator.NotIn,
    ...NUMERIC_AFFINITY_OPERATORS,
  ].includes(operator);

export const getAffinityOperators = (type: AffinityType): AffinityOperator[] =>
  type === AffinityType.NodeAffinity
    ? [...LABEL_SELECTOR_OPERATORS, ...NUMERIC_AFFINITY_OPERATORS]
    : LABEL_SELECTOR_OPERATORS;

export const getAffinityRuleTypeLabel = (type: AffinityType): string => {
  switch (type) {
    case AffinityType.NodeAffinity:
      return 'Node Affinity';
    case AffinityType.PodAffinity:
      return 'Pod Affinity';
    case AffinityType.PodAntiAffinity:
      return 'Pod Anti-Affinity';
    default:
      return '';
  }
};

export const getAffinityComponentLabel = (
  dbType: DbType,
  component: AffinityComponent
): string => {
  switch (component) {
    case AffinityComponent.Proxy:
      return capitalize(getProxyUnitNamesFromDbType(dbType).singular);
    case AffinityComponent.ConfigServer:
      return 'Config Server';
    case AffinityComponent.DbNode:
      return 'Instance Node';
    default:
      return '';
  }
};

export const fileToBase64 = (file: File) =>
  new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.readAsDataURL(file);
    reader.onload = () => {
      const result = reader.result as string;
      const base64 = result.split(',')[1];
      resolve(base64);
    };
    reader.onerror = reject;
  });
