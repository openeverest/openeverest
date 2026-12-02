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

import type { HttpApi } from '@generated/api-types';
import { api } from './api';

type ClusterList =
  HttpApi.paths['/clusters']['get']['responses']['200']['content']['application/json'];

export type ClusterRegistration =
  HttpApi.components['schemas']['ClusterRegistration'];

export const getClustersFn = async (): Promise<ClusterList> => {
  const response = await api.get<ClusterList>('clusters');
  return response.data;
};

export const registerClusterFn = async (registration: ClusterRegistration) => {
  const response = await api.post('clusters', registration);
  return response.data;
};

export const deleteClusterFn = async (name: string) => {
  await api.delete(`clusters/${name}`);
};
