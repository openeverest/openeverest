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
import { api } from './api';
import {
  PodSchedulingPolicy,
  PodSchedulingPolicyGetPayload,
} from 'shared-types/affinity.types';

export const getPodSchedulingPolicies = async (
  dbType?: DbEngineType,
  hasRules = false
) => {
  const response = await api.get<PodSchedulingPolicyGetPayload>(
    'pod-scheduling-policies',
    {
      params: {
        ...(dbType && { engineType: dbType }),
        hasRules,
      },
    }
  );
  return response.data;
};

export const getPodSchedulingPolicy = async (name: string) => {
  const response = await api.get<PodSchedulingPolicy>(
    `pod-scheduling-policies/${name}`
  );
  return response.data;
};

export const createPodSchedulingPolicy = async (
  name: string,
  dbType: DbEngineType
) => {
  const response = await api.post('pod-scheduling-policies', {
    metadata: {
      name,
    },
    spec: {
      engineType: dbType,
    },
  });
  return response;
};

export const updatePodSchedulingPolicy = async (
  policy: PodSchedulingPolicy
) => {
  const response = await api.put<PodSchedulingPolicy>(
    `pod-scheduling-policies/${policy.metadata.name}`,
    policy,
    {
      disableNotifications: (e) => e.status === 409,
    }
  );
  return response.data;
};

export const deletePodSchedulingPolicy = async (name: string) => {
  const response = await api.delete(`pod-scheduling-policies/${name}`);
  return response;
};
