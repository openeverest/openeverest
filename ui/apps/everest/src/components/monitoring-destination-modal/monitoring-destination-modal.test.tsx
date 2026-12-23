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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AxiosError, AxiosHeaders } from 'axios';
import {
  createSecretFn,
  deleteSecretFn,
  getSecretFn,
  getSecretsFn,
  patchSecretFn,
} from 'api/secrets';
import {
  createMonitoringDestinationFn,
  getMonitoringDestinationFn,
  updateMonitoringDestinationFn,
} from 'api/monitoring-destinations';
import {
  MonitoringClass,
  MonitoringDestination,
} from 'shared-types/monitoring-destinations.types';
import { Messages as ConstraintMessages } from 'components/ui-generator/utils/openapi-constraints/openapi-constraints.messages';
import { TestWrapper } from 'utils/test';
import { MonitoringDestinationModal } from './monitoring-destination-modal';
import { MonitoringDestinationTarget } from './monitoring-destination-modal.types';

vi.mock('api/secrets', () => ({
  createSecretFn: vi.fn(),
  deleteSecretFn: vi.fn(),
  getSecretFn: vi.fn(),
  getSecretsFn: vi.fn(),
  patchSecretFn: vi.fn(),
}));
vi.mock('api/monitoring-destinations', () => ({
  createMonitoringDestinationFn: vi.fn(),
  updateMonitoringDestinationFn: vi.fn(),
  deleteMonitoringDestinationFn: vi.fn(),
  getMonitoringDestinationFn: vi.fn(),
  getMonitoringDestinationsFn: vi.fn(),
}));
vi.mock('api/monitoring-bindings', () => ({
  getMonitoringBindingsFn: vi.fn().mockResolvedValue({ items: [] }),
}));
const rbacMocks = vi.hoisted(() => ({
  patchSecretReviewFails: false,
  // Checks secrets:use on one Secret, as per-Secret grants allow it.
  check: vi.fn<
    (action: string, resource: string, object: string) => Promise<boolean>
  >(async () => true),
}));
vi.mock(
  'hooks/api/self-access-reviews/useNamespaceOperationReviews',
  async () => {
    const { namespaceReviews } = await import(
      'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures'
    );
    const reviews = namespaceReviews({ authorized: ['team-a'] });
    return { useNamespaceOperationReviews: () => reviews };
  }
);
vi.mock(
  'hooks/api/self-access-reviews/useOperationReview',
  async (importOriginal) => {
    const { decisionReview, failedReview, scopeReview } = await import(
      'hooks/api/self-access-reviews/__mocks__/operation-review.fixtures'
    );
    // Lists leave a name unbound, so they get a scope; the rest a decision.
    const allowed = {
      list: scopeReview('all'),
      item: decisionReview('allowed'),
    };
    const failed = failedReview();
    return {
      ...(await importOriginal<
        typeof import('hooks/api/self-access-reviews/useOperationReview')
      >()),
      useOperationReview: ({ operation }: { operation: string }) =>
        operation === 'patchSecret' && rbacMocks.patchSecretReviewFails
          ? failed
          : operation.startsWith('list')
            ? allowed.list
            : allowed.item,
    };
  }
);

// useCanUseSecret asks again right before a save.
vi.mock(
  'hooks/api/self-access-reviews/useSelfAccessReview',
  async (importOriginal) => ({
    ...(await importOriginal<
      typeof import('hooks/api/self-access-reviews/useSelfAccessReview')
    >()),
    useFreshSelfAccessReview:
      () =>
      async (request: {
        operation: string;
        params?: { namespace?: string; name?: string };
      }) => {
        const allowed = await rbacMocks.check(
          'use',
          'secrets',
          `${request.params?.namespace}/${request.params?.name}`
        );
        return {
          id: request.operation,
          decision: allowed ? 'allowed' : 'denied',
        };
      },
  })
);

const conflict = new AxiosError('exists', '409', undefined, undefined, {
  status: 409,
  statusText: 'Conflict',
  data: {},
  headers: {},
  config: { headers: new AxiosHeaders() },
});

const pmmCredentialsLabels = {
  'openeverest.io/monitoring-class': 'pmm',
  'openeverest.io/definition': 'ServiceAccountToken',
};

// The reference PMM class: url in the destination form, a token per mode.
const pmm: MonitoringClass = {
  metadata: { name: 'pmm' },
  spec: {
    controllerName: 'openeverest.io/monitoring-pmm',
    displayName: 'PMM',
    authModes: [
      { name: 'ServiceAccountToken', credentials: { required: ['token'] } },
    ],
    destinationParametersSchema: {
      openAPIV3Schema: {
        type: 'object',
        required: ['url'],
        properties: {
          url: { type: 'string', pattern: '^https?://[^/?#@]+/?$' },
        },
      },
    },
  },
  status: {
    conditions: [
      {
        type: 'Accepted',
        status: 'True',
        reason: 'Accepted',
        message: '',
        lastTransitionTime: '2026-01-01T00:00:00Z',
      },
    ],
    providers: [
      { name: 'percona-server-mongodb', disruption: 'RollingRestart' },
    ],
  },
};
const pmmUiSchema = {
  destination: {
    components: {
      url: {
        path: 'parameters.url',
        uiType: 'text',
        fieldParams: { label: 'PMM server URL' },
        validation: { required: true },
      },
    },
  },
  credentials: {
    ServiceAccountToken: {
      components: {
        token: {
          path: 'token',
          uiType: 'text',
          fieldParams: { label: 'Service account token', type: 'password' },
          validation: { required: true },
        },
      },
    },
  },
};
Reflect.set(pmm.spec, 'uiSchema', pmmUiSchema);

// No uiSchema: the destination form is generated from the parameters schema.
const prometheus: MonitoringClass = {
  metadata: { name: 'prometheus' },
  spec: {
    controllerName: 'openeverest.io/monitoring-prometheus',
    displayName: 'Prometheus',
    authModes: [{ name: 'Anonymous' }],
    destinationParametersSchema: {
      openAPIV3Schema: {
        type: 'object',
        required: ['interval'],
        properties: {
          interval: { type: 'string', description: 'Scrape interval' },
          podMonitorLabels: {
            type: 'object',
            additionalProperties: { type: 'string' },
          },
          endpoints: {
            type: 'array',
            items: { type: 'string', pattern: '^https?://' },
          },
          relabelings: { type: 'array', items: { type: 'object' } },
        },
      },
    },
  },
  status: pmm.status,
};

const renderModal = (
  target?: MonitoringDestinationTarget,
  classes: MonitoringClass[] = [pmm]
) => {
  const onClose = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <TestWrapper>
        <MonitoringDestinationModal
          target={target}
          classes={classes}
          namespaces={['team-a']}
          onClose={onClose}
        />
      </TestWrapper>
    </QueryClientProvider>
  );
  return onClose;
};

const fillPmmDestination = async () => {
  fireEvent.change(screen.getByTestId('text-input-name'), {
    target: { value: 'pmm-prod' },
  });
  fireEvent.mouseDown(
    within(screen.getByTestId('select-class-name-button')).getByRole('combobox')
  );
  fireEvent.click(screen.getByRole('option', { name: 'PMM' }));
  fireEvent.change(await screen.findByLabelText(/PMM server URL/), {
    target: { value: 'https://pmm.example.com' },
  });
  fireEvent.change(screen.getByLabelText(/Service account token/), {
    target: { value: 's3cr3t' },
  });
};

const submit = async () => {
  const button = screen.getByTestId('form-dialog-add');
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
};

describe('MonitoringDestinationModal', () => {
  beforeEach(() => {
    rbacMocks.patchSecretReviewFails = false;
    rbacMocks.check.mockReset().mockResolvedValue(true);
    vi.mocked(createSecretFn).mockReset().mockResolvedValue({});
    vi.mocked(getSecretFn)
      .mockReset()
      .mockResolvedValue({
        metadata: {
          name: 'monitoring-destination-pmm-prod-credentials',
          labels: pmmCredentialsLabels,
        },
      });
    vi.mocked(deleteSecretFn).mockReset().mockResolvedValue();
    vi.mocked(createMonitoringDestinationFn)
      .mockReset()
      .mockResolvedValue({ spec: { classRef: { name: 'pmm' } } });
  });

  it('stores the credentials in a Secret the destination references', async () => {
    const onClose = renderModal();
    await fillPmmDestination();
    await submit();

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(createSecretFn).toHaveBeenCalledWith('main', 'team-a', {
      metadata: {
        name: 'monitoring-destination-pmm-prod-credentials',
        labels: pmmCredentialsLabels,
      },
      stringData: { token: 's3cr3t' },
    });
    expect(createMonitoringDestinationFn).toHaveBeenCalledWith(
      'main',
      'team-a',
      {
        metadata: { name: 'pmm-prod' },
        spec: {
          classRef: { name: 'pmm' },
          authentication: {
            mode: 'ServiceAccountToken',
            credentialsSecretRef: {
              name: 'monitoring-destination-pmm-prod-credentials',
            },
          },
          parameters: { url: 'https://pmm.example.com' },
        },
      }
    );
  });

  it("refuses a server URL the class's schema refuses, before saving", async () => {
    renderModal();
    await fillPmmDestination();
    fireEvent.change(screen.getByLabelText(/PMM server URL/), {
      target: { value: 'https://pmm.example.com/graph' },
    });

    expect(
      await screen.findByText(ConstraintMessages.pattern)
    ).toBeInTheDocument();
    expect(screen.getByTestId('form-dialog-add')).toBeDisabled();
  });

  it('points to an existing Secret when the name is taken, and saves with it', async () => {
    vi.mocked(createSecretFn).mockRejectedValue(conflict);
    vi.mocked(getSecretsFn).mockResolvedValue([
      {
        metadata: {
          name: 'monitoring-destination-pmm-prod-credentials',
          labels: pmmCredentialsLabels,
        },
      },
    ]);
    const onClose = renderModal();
    await fillPmmDestination();
    await submit();

    expect(
      await screen.findByText(
        /monitoring-destination-pmm-prod-credentials already exists. Pick it under "Use an existing Secret"/
      )
    ).toBeInTheDocument();
    expect(createMonitoringDestinationFn).not.toHaveBeenCalled();

    fireEvent.click(screen.getByLabelText('Use an existing Secret'));
    fireEvent.mouseDown(
      within(
        await screen.findByTestId('select-existing-secret-name-button')
      ).getByRole('combobox')
    );
    fireEvent.click(
      await screen.findByRole('option', {
        name: 'monitoring-destination-pmm-prod-credentials',
      })
    );
    await submit();

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(getSecretsFn).toHaveBeenCalledWith('main', 'team-a', {
      monitoringClass: 'pmm',
      definition: 'ServiceAccountToken',
    });
    expect(createSecretFn).toHaveBeenCalledTimes(1);
    expect(createMonitoringDestinationFn).toHaveBeenCalledWith(
      'main',
      'team-a',
      expect.objectContaining({
        spec: expect.objectContaining({
          authentication: {
            mode: 'ServiceAccountToken',
            credentialsSecretRef: {
              name: 'monitoring-destination-pmm-prod-credentials',
            },
          },
        }),
      })
    );
  });

  it('does not point to a taken name whose Secret holds other credentials', async () => {
    vi.mocked(createSecretFn).mockRejectedValue(conflict);
    vi.mocked(getSecretFn).mockResolvedValue({
      metadata: {
        name: 'monitoring-destination-pmm-prod-credentials',
        labels: { 'openeverest.io/provider': 'psmdb' },
      },
    });
    renderModal();
    await fillPmmDestination();
    await submit();

    expect(
      await screen.findByText(
        /doesn't hold credentials for this monitoring class/
      )
    ).toBeInTheDocument();
    expect(createMonitoringDestinationFn).not.toHaveBeenCalled();
  });

  it('stays open after rolling back a refused destination', async () => {
    vi.mocked(createMonitoringDestinationFn).mockRejectedValue(new Error('no'));
    const onClose = renderModal();
    await fillPmmDestination();
    await submit();

    await waitFor(() =>
      expect(deleteSecretFn).toHaveBeenCalledWith(
        'main',
        'team-a',
        'monitoring-destination-pmm-prod-credentials'
      )
    );
    expect(onClose).not.toHaveBeenCalled();
  });

  const storedPmm = (): MonitoringDestination => {
    const stored: MonitoringDestination = {
      metadata: { name: 'pmm-prod', namespace: 'team-a', resourceVersion: '1' },
      spec: {
        classRef: { name: 'pmm' },
        authentication: {
          mode: 'ServiceAccountToken',
          credentialsSecretRef: { name: 'pmm-credentials' },
        },
      },
      status: { attachedInstances: 2 },
    };
    Reflect.set(stored.spec, 'parameters', { url: 'https://pmm.example.com' });
    return stored;
  };

  it('offers no credentials update while the Secret update review failed', async () => {
    rbacMocks.patchSecretReviewFails = true;
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    expect(
      await screen.findByLabelText('Keep pmm-credentials')
    ).toBeInTheDocument();
    expect(
      screen.queryByLabelText('Enter new credentials')
    ).not.toBeInTheDocument();
  });

  it('updates the credentials in the Secret the destination uses', async () => {
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    vi.mocked(getSecretFn).mockResolvedValue({
      metadata: { name: 'pmm-credentials', resourceVersion: '7' },
    });
    vi.mocked(patchSecretFn).mockReset().mockResolvedValue({});
    vi.mocked(updateMonitoringDestinationFn)
      .mockReset()
      .mockResolvedValue(storedPmm());
    const onClose = renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    fireEvent.click(await screen.findByLabelText('Enter new credentials'));
    fireEvent.change(await screen.findByLabelText(/Service account token/), {
      target: { value: 'n3w' },
    });
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(patchSecretFn).toHaveBeenCalledWith(
      'main',
      'team-a',
      'pmm-credentials',
      { metadata: { resourceVersion: '7' }, stringData: { token: 'n3w' } }
    );
    expect(createSecretFn).not.toHaveBeenCalled();
    expect(updateMonitoringDestinationFn).toHaveBeenCalledWith(
      'main',
      'team-a',
      expect.objectContaining({
        spec: expect.objectContaining({
          authentication: {
            mode: 'ServiceAccountToken',
            credentialsSecretRef: { name: 'pmm-credentials' },
          },
        }),
      })
    );
  });

  it('replaces the credentials in place without permission to use the Secret, as the spec stays', async () => {
    rbacMocks.check.mockResolvedValue(false);
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    vi.mocked(getSecretFn).mockResolvedValue({
      metadata: { name: 'pmm-credentials', resourceVersion: '7' },
    });
    vi.mocked(patchSecretFn).mockReset().mockResolvedValue({});
    vi.mocked(updateMonitoringDestinationFn)
      .mockReset()
      .mockResolvedValue(storedPmm());
    const onClose = renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    fireEvent.click(await screen.findByLabelText('Enter new credentials'));
    fireEvent.change(await screen.findByLabelText(/Service account token/), {
      target: { value: 'n3w' },
    });
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(patchSecretFn).toHaveBeenCalled();
  });

  it('refuses changing the destination without permission to use its Secret, writing nothing', async () => {
    rbacMocks.check.mockImplementation(
      async (_action, _resource, object) => object !== 'team-a/pmm-credentials'
    );
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    vi.mocked(patchSecretFn).mockReset();
    vi.mocked(updateMonitoringDestinationFn).mockReset();
    const onClose = renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    fireEvent.click(await screen.findByLabelText('Enter new credentials'));
    fireEvent.change(await screen.findByLabelText(/Service account token/), {
      target: { value: 'n3w' },
    });
    fireEvent.change(screen.getByLabelText(/PMM server URL/), {
      target: { value: 'https://pmm2.example.com' },
    });
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    expect(
      await screen.findByText(
        /needs permission to use Secret pmm-credentials in the team-a namespace/
      )
    ).toBeInTheDocument();
    expect(rbacMocks.check).toHaveBeenCalledWith(
      'use',
      'secrets',
      'team-a/pmm-credentials'
    );
    expect(patchSecretFn).not.toHaveBeenCalled();
    expect(updateMonitoringDestinationFn).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('keeps the user edits when the destination changed meanwhile', async () => {
    const changed = storedPmm();
    changed.metadata = { ...changed.metadata, resourceVersion: '2' };
    changed.spec.tls = { insecureSkipVerify: true };
    vi.mocked(getMonitoringDestinationFn)
      .mockResolvedValueOnce(storedPmm())
      .mockResolvedValue(changed);
    vi.mocked(updateMonitoringDestinationFn)
      .mockReset()
      .mockRejectedValue(conflict);
    renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    const url = await screen.findByLabelText(/PMM server URL/);
    await waitFor(() => expect(url).toHaveValue('https://pmm.example.com'));
    fireEvent.change(url, { target: { value: 'https://pmm2.example.com' } });
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    expect(
      await screen.findByText(/This destination was changed meanwhile/)
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(
        screen.getByLabelText('Skip TLS certificate verification')
      ).toBeChecked()
    );
    expect(screen.getByLabelText(/PMM server URL/)).toHaveValue(
      'https://pmm2.example.com'
    );
  });

  it('opens unchanged with the empty rows of a map and a list that hold no entries', async () => {
    // The PMM class with two more fields the saved destination has no value
    // for.
    const withRows = structuredClone(pmm);
    Reflect.set(withRows.spec, 'uiSchema', {
      ...pmmUiSchema,
      destination: {
        components: {
          ...pmmUiSchema.destination.components,
          labels: {
            uiType: 'map',
            path: 'parameters.labels',
            itemTemplate: {
              uiType: 'group',
              groupType: 'line',
              components: {
                key: { uiType: 'text', path: 'key' },
                value: { uiType: 'text', path: 'value' },
              },
            },
          },
          args: {
            uiType: 'list',
            path: 'parameters.args',
            itemTemplate: { uiType: 'text' },
          },
        },
      },
    });
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    vi.mocked(updateMonitoringDestinationFn)
      .mockReset()
      .mockResolvedValue(storedPmm());
    const onClose = renderModal({ namespace: 'team-a', name: 'pmm-prod' }, [
      withRows,
    ]);

    const key = await screen.findByRole('textbox', { name: 'Key 1' });
    expect(key).toHaveValue('');
    // The warning follows the parameters' dirty state.
    expect(
      screen.queryByTestId('monitoring-destination-restart')
    ).not.toBeInTheDocument();

    fireEvent.change(key, { target: { value: 'team' } });
    expect(
      await screen.findByTestId('monitoring-destination-restart')
    ).toBeInTheDocument();

    // Emptied again, the rows stand for no entry: the parameters are sent as
    // they were saved.
    fireEvent.change(key, { target: { value: '' } });
    await waitFor(() =>
      expect(
        screen.queryByTestId('monitoring-destination-restart')
      ).not.toBeInTheDocument()
    );
    const save = screen.getByTestId('form-dialog-save');
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(
      vi.mocked(updateMonitoringDestinationFn).mock.calls[0]
    ).toContainEqual(
      expect.objectContaining({
        spec: expect.objectContaining({
          parameters: { url: 'https://pmm.example.com' },
        }),
      })
    );
  });

  it('warns about restarting the attached instances only once the parameters change', async () => {
    vi.mocked(getMonitoringDestinationFn).mockResolvedValue(storedPmm());
    renderModal({ namespace: 'team-a', name: 'pmm-prod' });

    const url = await screen.findByLabelText(/PMM server URL/);
    await waitFor(() => expect(url).toHaveValue('https://pmm.example.com'));
    expect(
      screen.queryByTestId('monitoring-destination-restart')
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByLabelText('Enter new credentials'));
    await screen.findAllByLabelText(/token/i);
    expect(
      screen.queryByTestId('monitoring-destination-restart')
    ).not.toBeInTheDocument();

    fireEvent.change(url, { target: { value: 'https://pmm2.example.com' } });
    expect(
      await screen.findByTestId('monitoring-destination-restart')
    ).toHaveTextContent('the 2 instances that send to this destination');
  });

  it(
    'generates list and map parameters from the class schema',
    { timeout: 15000 },
    async () => {
      const onClose = renderModal(undefined, [prometheus]);
      fireEvent.change(screen.getByTestId('text-input-name'), {
        target: { value: 'prom' },
      });
      fireEvent.mouseDown(
        within(screen.getByTestId('select-class-name-button')).getByRole(
          'combobox'
        )
      );
      fireEvent.click(screen.getByRole('option', { name: 'Prometheus' }));

      expect(
        await screen.findByText(
          'Not editable here: relabelings. Set them through the API.'
        )
      ).toBeInTheDocument();
      fireEvent.change(screen.getByLabelText(/interval/), {
        target: { value: '30s' },
      });
      fireEvent.click(
        screen.getByTestId('spec.parameters.podMonitorLabels-add')
      );
      fireEvent.click(screen.getByTestId('spec.parameters.endpoints-add'));
      fireEvent.change(screen.getByRole('textbox', { name: 'Key 1' }), {
        target: { value: 'release' },
      });
      const values = screen.getAllByRole('textbox', { name: 'Value 1' });
      fireEvent.change(values[0], { target: { value: 'kube-prom' } });
      fireEvent.change(values[1], {
        target: { value: 'https://prom.example.com' },
      });
      await submit();

      await waitFor(() => expect(onClose).toHaveBeenCalled());
      expect(createSecretFn).not.toHaveBeenCalled();
      expect(createMonitoringDestinationFn).toHaveBeenCalledWith(
        'main',
        'team-a',
        {
          metadata: { name: 'prom' },
          spec: {
            classRef: { name: 'prometheus' },
            authentication: { mode: 'Anonymous' },
            parameters: {
              interval: '30s',
              podMonitorLabels: { release: 'kube-prom' },
              endpoints: ['https://prom.example.com'],
            },
          },
        }
      );
    }
  );
});
