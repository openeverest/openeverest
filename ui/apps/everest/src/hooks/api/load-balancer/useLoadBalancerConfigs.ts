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

import { DbEngineType } from '@openeverest/types';
import {
  useMutation,
  UseMutationOptions,
  useQuery,
} from '@tanstack/react-query';
import {
  createLoadBalancerConfigFn,
  deleteParticularLoadBalancerConfigFn,
  getLoadBalancerConfigsFn,
  getParticularLoadBalancerConfigFn,
  updateLoadBalancerConfigFn,
} from 'api/loadBalancer';
import {
  LoadBalancerConfig,
  LoadBalancerConfigList,
} from 'shared-types/loadbalancer.types';
import { PerconaQueryOptions } from 'shared-types/query.types';

export const useLoadBalancerConfigs = (
  LOAD_BALANCER_CONFIGS_QUERY_KEY: string,
  dbType?: DbEngineType,
  options?: PerconaQueryOptions<LoadBalancerConfigList, unknown>
) =>
  useQuery({
    queryKey: [LOAD_BALANCER_CONFIGS_QUERY_KEY],
    queryFn: () => getLoadBalancerConfigsFn(dbType),
    select: (data) => ({
      ...data,
      items: (data.items || []).map((config) => ({
        ...config,
        metadata: {
          ...config.metadata,
          finalizers: config.metadata.finalizers || [],
        },
      })),
    }),
    ...options,
  });

export const useLoadBalancerConfig = (
  configName: string,
  options?: PerconaQueryOptions<LoadBalancerConfig, unknown, LoadBalancerConfig>
) =>
  useQuery({
    queryKey: ['load-balancer-config', configName],
    queryFn: () => getParticularLoadBalancerConfigFn(configName),
    select: (config) => ({
      ...config,
      metadata: {
        ...config.metadata,
        finalizers: config.metadata.finalizers || [],
      },
    }),
    enabled: !!configName,
    ...options,
  });

export const useCreateLoadBalancerConfig = (
  CREATE_LOAD_BALANCER_CONFIG_QUERY_KEY: string
) => {
  return useMutation({
    mutationKey: [CREATE_LOAD_BALANCER_CONFIG_QUERY_KEY],
    mutationFn: (configName: string) => createLoadBalancerConfigFn(configName),
  });
};

export const useUpdateLoadBalancerConfig = (
  configName: string,
  UPDATE_LOAD_BALANCER_CONFIG_QUERY_KEY: string,
  options?: UseMutationOptions<LoadBalancerConfig, unknown, LoadBalancerConfig>
) => {
  return useMutation<LoadBalancerConfig, unknown, LoadBalancerConfig>({
    mutationKey: [UPDATE_LOAD_BALANCER_CONFIG_QUERY_KEY, configName],
    mutationFn: (payload: LoadBalancerConfig) =>
      updateLoadBalancerConfigFn(configName, payload),
    ...options,
  });
};

export const useDeleteLoadBalancerConfig = (
  DELETE_LOAD_BALANCER_CONFIG_QUERY_KEY: string
) => {
  return useMutation({
    mutationKey: [DELETE_LOAD_BALANCER_CONFIG_QUERY_KEY],
    mutationFn: (configName: string) =>
      deleteParticularLoadBalancerConfigFn(configName),
  });
};
