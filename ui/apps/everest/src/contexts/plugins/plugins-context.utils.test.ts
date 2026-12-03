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

import { withClusterQuery } from './plugins-context.utils';

describe('withClusterQuery', () => {
  it('adds the selected cluster to plugin backend requests', () => {
    expect(
      withClusterQuery('/api/users?namespace=default&instance=inst-1', 'spoke')
    ).toBe('/api/users?namespace=default&instance=inst-1&k8sCluster=spoke');
  });

  it('makes the host selection authoritative over a plugin-supplied value', () => {
    expect(withClusterQuery('/api/users?k8sCluster=main', 'spoke')).toBe(
      '/api/users?k8sCluster=spoke'
    );
  });
});
