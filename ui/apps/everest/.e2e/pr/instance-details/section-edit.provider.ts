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

// A Provider with no controller behind it: the UI and the API only read its
// CR, so what they do with an instance is testable without a running database.
export const PROVIDER_NAME = 'e2e-section-edit';

export const providerManifest = {
  apiVersion: 'core.openeverest.io/v1',
  kind: 'Provider',
  metadata: { name: PROVIDER_NAME },
  spec: {
    componentTypes: {
      postgresql: {
        defaultVersion: '17.0',
        versions: [{ version: '17.0', image: 'postgres:17.0' }],
      },
    },
    components: {
      engine: { type: 'postgresql' },
      hidden: { type: 'postgresql' },
    },
    topologies: {
      cluster: { components: { engine: {}, hidden: { optional: true } } },
    },
    uiSchema: {
      cluster: {
        sections: {
          resources: {
            label: 'Resources',
            components: {
              cpu: {
                uiType: 'quantity',
                path: 'spec.components.engine.resources.limits.cpu',
                fieldParams: { label: 'CPU', unit: 'cores' },
              },
              memory: {
                uiType: 'quantity',
                path: 'spec.components.engine.resources.limits.memory',
                fieldParams: { label: 'Memory', unit: 'Gi' },
              },
              disk: {
                uiType: 'number',
                path: 'spec.components.engine.storage.size',
                fieldParams: { label: 'Disk', badge: 'Gi', badgeToApi: true },
              },
              hiddenNodes: {
                uiType: 'group',
                groupType: 'toggleable',
                label: 'Hidden nodes',
                components: {
                  replicas: {
                    uiType: 'number',
                    path: 'spec.components.hidden.replicas',
                    fieldParams: { label: 'Hidden replicas' },
                  },
                  disk: {
                    uiType: 'number',
                    path: 'spec.components.hidden.storage.size',
                    fieldParams: {
                      label: 'Hidden disk',
                      badge: 'Gi',
                      badgeToApi: true,
                    },
                  },
                },
              },
            },
          },
        },
        sectionsOrder: ['resources'],
      },
    },
  },
};

// What a provider reports once it has brought the instance up.
export const readyStatus = () => ({
  phase: 'Provisioned',
  conditions: [
    {
      type: 'Ready',
      status: 'True',
      reason: 'Ready',
      message: '',
      lastTransitionTime: new Date().toISOString(),
    },
  ],
});
