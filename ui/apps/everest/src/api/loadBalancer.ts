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

import {
  LoadBalancerConfig,
  LoadBalancerConfigList,
} from 'shared-types/loadbalancer.types';
import { api } from './api';
import { DbEngineType } from '@openeverest/types';

const loadBalancerUrl = '/load-balancer-configs';

export const getLoadBalancerConfigsFn = async (dbType?: DbEngineType) => {
  const response = await api.get<LoadBalancerConfigList>(`${loadBalancerUrl}`, {
    params: {
      ...(dbType && { engineType: dbType }),
    },
  });

  return response.data;
};

export const getParticularLoadBalancerConfigFn = async (configName: string) => {
  const response = await api.get<LoadBalancerConfig>(
    `${loadBalancerUrl}/${configName}`
  );
  return response.data;
};

export const createLoadBalancerConfigFn = async (name: string) => {
  const response = await api.post<LoadBalancerConfig>(`${loadBalancerUrl}`, {
    metadata: {
      name,
    },
    spec: {
      annotations: {},
    },
  });

  return response.data;
};

export const updateLoadBalancerConfigFn = async (
  configName: string,
  payload: LoadBalancerConfig
) => {
  const response = await api.put(`${loadBalancerUrl}/${configName}`, payload, {
    disableNotifications: (e) => e.status === 409,
  });
  return response.data;
};

export const deleteParticularLoadBalancerConfigFn = async (
  configName: string
) => {
  const response = await api.delete(`${loadBalancerUrl}/${configName}`);
  return response.data;
};
