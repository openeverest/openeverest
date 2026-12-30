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

import { AxiosError, AxiosHeaders } from 'axios';
import {
  type Component,
  FieldType,
  GroupType,
} from 'components/ui-generator/ui-generator.types';
import { preprocessSchema } from 'components/ui-generator/utils/preprocess/preprocess-schema';
import { TOGGLEABLE_SWITCHES_KEY } from 'components/ui-generator/utils/toggleable/toggleable';
import type { Instance, Provider } from 'shared-types/api.types';
import { getSectionEditValidationIssue } from './section-edit-validation-alert.utils';

const numberField = (path: string, label: string): Component => ({
  uiType: FieldType.Number,
  path,
  fieldParams: { label },
});

const { sections } = preprocessSchema({
  replicaSet: {
    sections: {
      resources: {
        label: 'Resources',
        components: {
          nodes: numberField('spec.components.engine.replicas', 'Nodes'),
          engineDisk: {
            uiType: 'group',
            groupType: GroupType.Toggleable,
            label: 'Engine disk',
            components: {
              size: numberField('spec.components.engine.storage.size', 'Disk'),
            },
          },
          hiddenNodes: {
            uiType: 'group',
            groupType: GroupType.Toggleable,
            label: 'Hidden nodes',
            components: {
              replicas: numberField(
                'spec.components.hidden.replicas',
                'Hidden replicas'
              ),
            },
          },
        },
      },
      advanced: {
        label: 'Advanced',
        components: {
          cpu: numberField(
            'spec.components.hidden.resources.limits.cpu',
            'Hidden CPU'
          ),
        },
      },
    },
  },
}).replicaSet;

const provider: Provider = {
  spec: {
    defaultTopology: 'replicaSet',
    topologies: {
      replicaSet: { components: { engine: {}, hidden: { optional: true } } },
    },
  },
};

const instance: Instance = {
  spec: {
    providerRef: { name: 'percona-server-mongodb' },
    components: {
      engine: { replicas: 3, storage: { size: '10Gi', type: 'Persistent' } },
      hidden: {
        type: 'mongod',
        replicas: 2,
        resources: { limits: { cpu: '1' } },
      },
    },
  },
};

const MESSAGE = 'Instance "orders" is invalid';

const getIssue = (
  field: string,
  components: Record<string, unknown>,
  switches: Record<string, boolean>
) =>
  getSectionEditValidationIssue({
    error: new AxiosError('Invalid', '422', undefined, undefined, {
      data: { message: MESSAGE, reason: 'Invalid', causes: [{ field }] },
      status: 422,
      statusText: 'Unprocessable Entity',
      headers: new AxiosHeaders(),
      config: { headers: new AxiosHeaders() },
    }),
    instance,
    submittedSpec: { components },
    formData: { [TOGGLEABLE_SWITCHES_KEY]: switches },
    sections,
    sectionKey: 'resources',
    provider,
  });

const hiddenOff = {
  'resources~hiddenNodes': false,
  'resources~engineDisk': true,
};
const engineDiskOff = {
  'resources~hiddenNodes': true,
  'resources~engineDisk': false,
};
const withoutHiddenReplicas = {
  ...instance.spec?.components,
  hidden: { type: 'mongod', resources: { limits: { cpu: '1' } } },
};
const withoutEngineDisk = {
  ...instance.spec?.components,
  engine: { replicas: 3 },
};

describe('getSectionEditValidationIssue', () => {
  it('names what keeps a component whose toggle was switched off', () => {
    expect(
      getIssue(
        'spec.components[hidden].replicas',
        withoutHiddenReplicas,
        hiddenOff
      )
    ).toEqual({
      message: MESSAGE,
      blockedToggles: [
        {
          label: 'Hidden nodes',
          component: 'hidden',
          remaining: [
            { path: 'spec.components.hidden.type' },
            {
              path: 'spec.components.hidden.resources.limits.cpu',
              field: { label: 'Hidden CPU', section: 'Advanced' },
            },
          ],
        },
      ],
    });
  });

  it.each([
    [
      'another field of the section',
      'spec.components[engine].replicas',
      withoutHiddenReplicas,
      hiddenOff,
    ],
    [
      'the whole component the toggle has a part of',
      'spec.components[engine]',
      withoutEngineDisk,
      engineDiskOff,
    ],
    ['the whole spec', 'spec', withoutHiddenReplicas, hiddenOff],
    [
      'a component the topology requires',
      'spec.components[engine].storage',
      withoutEngineDisk,
      engineDiskOff,
    ],
  ])(
    'does not blame the toggle for a refusal of %s',
    (_, field, components, switches) => {
      expect(getIssue(field, components, switches)).toEqual({
        message: MESSAGE,
        blockedToggles: [],
      });
    }
  );
});
