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

import { act, render, screen, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { updateAuthorizationReviewRevision } from 'api/authorization-revision-source';
import AuthContext from 'contexts/auth/auth.context';
import type { UserAuthStatus } from 'contexts/auth/auth.context.types';
import type { OperationReview } from 'hooks/api/self-access-reviews/useOperationReview';
import type { PluginDescriptor } from './plugins.context.types';
import { PluginProvider, usePlugins } from './plugins.context';

const testState = vi.hoisted(
  (): {
    clusterName: string;
    descriptors: PluginDescriptor[];
    reviews: OperationReview[];
    loadPluginDescriptors: ReturnType<typeof vi.fn>;
    loadPluginRegistration: ReturnType<typeof vi.fn>;
    useOperationReviews: ReturnType<typeof vi.fn>;
  } => ({
    clusterName: 'main',
    descriptors: [],
    reviews: [],
    loadPluginDescriptors: vi.fn(),
    loadPluginRegistration: vi.fn(),
    useOperationReviews: vi.fn(),
  })
);

vi.mock('hooks/api/useClusterName', () => ({
  useClusterName: () => testState.clusterName,
}));

vi.mock('hooks/api/self-access-reviews/useOperationReview', () => ({
  useOperationReviews: testState.useOperationReviews,
}));

vi.mock('./plugin-loader', () => ({
  loadPluginDescriptors: testState.loadPluginDescriptors,
  loadPluginRegistration: testState.loadPluginRegistration,
}));

const authoritativeReview = (
  decision: 'allowed' | 'denied' | 'conditional' | 'error'
): OperationReview => ({
  state: 'answered',
  answerKind: 'decision',
  answer: { id: 'review', decision },
  decision,
  isAllowed: decision === 'allowed',
  canOpenForm: decision === 'allowed' || decision === 'conditional',
  isDenied: decision === 'denied',
  isConditional: decision === 'conditional',
  isLoading: false,
  isRevalidating: false,
  isError: false,
  ensureFresh: async () => ({ id: 'review', decision: 'allowed' }),
});

const loadingReview: OperationReview = {
  state: 'loading',
  answerKind: 'none',
  isAllowed: false,
  canOpenForm: false,
  isDenied: false,
  isConditional: false,
  isLoading: true,
  isRevalidating: false,
  isError: false,
  ensureFresh: async () => ({ id: 'review', decision: 'allowed' }),
};

const transportErrorReview: OperationReview = {
  state: 'error',
  answerKind: 'none',
  isAllowed: false,
  canOpenForm: false,
  isDenied: false,
  isConditional: false,
  isLoading: false,
  isRevalidating: false,
  isError: true,
  error: new Error('review unavailable'),
  ensureFresh: async () => ({ id: 'review', decision: 'allowed' }),
};

const Probe = () => {
  const { plugins, loading } = usePlugins();
  return (
    <div>
      <span data-testid="loading">{loading ? 'yes' : 'no'}</span>
      <span data-testid="plugins">
        {plugins.map((plugin) => plugin.name).join(',')}
      </span>
    </div>
  );
};

const renderProvider = (
  children: ReactNode,
  authStatus: UserAuthStatus = 'loggedIn'
) => (
  <AuthContext.Provider
    value={{
      authStatus,
      login: vi.fn(),
      logout: vi.fn(),
      setRedirectRoute: vi.fn(),
      redirectRoute: null,
      isSsoEnabled: false,
    }}
  >
    <PluginProvider>{children}</PluginProvider>
  </AuthContext.Provider>
);

const descriptor = (name: string): PluginDescriptor => ({
  name,
  displayName: name,
  bundleUrl: `/plugins/${name}.js`,
});

describe('PluginProvider authorization admission', () => {
  beforeEach(() => {
    testState.clusterName = 'main';
    testState.descriptors = [];
    testState.reviews = [];
    testState.loadPluginDescriptors.mockReset();
    testState.loadPluginRegistration.mockReset();
    testState.useOperationReviews.mockReset();
    testState.loadPluginDescriptors.mockImplementation(() =>
      Promise.resolve(testState.descriptors)
    );
    testState.loadPluginRegistration.mockImplementation(
      (_clusterName: string, pluginDescriptor: PluginDescriptor) =>
        Promise.resolve({
          name: pluginDescriptor.name,
          extensions: [],
        })
    );
    testState.useOperationReviews.mockImplementation(() => testState.reviews);
  });

  it('batches exact usePlugin reviews and registers only allowed descriptors', async () => {
    testState.descriptors = [descriptor('reader'), descriptor('writer')];
    testState.reviews = [
      authoritativeReview('allowed'),
      authoritativeReview('denied'),
    ];

    render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(testState.loadPluginRegistration).toHaveBeenCalledWith(
        'main',
        testState.descriptors[0]
      )
    );
    expect(testState.loadPluginRegistration).not.toHaveBeenCalledWith(
      'main',
      testState.descriptors[1]
    );
    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('reader')
    );
    expect(testState.useOperationReviews).toHaveBeenCalledWith(
      [
        {
          operation: 'usePlugin',
          params: { cluster: 'main', name: 'reader' },
        },
        {
          operation: 'usePlugin',
          params: { cluster: 'main', name: 'writer' },
        },
      ],
      { enabled: true }
    );
  });

  it.each([
    ['denied', authoritativeReview('denied')],
    ['conditional', authoritativeReview('conditional')],
    ['answer error', authoritativeReview('error')],
    ['transport error', transportErrorReview],
  ])('does not register a plugin with a %s review', async (_, review) => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [review];

    render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(testState.useOperationReviews).toHaveBeenCalledWith(
        [
          {
            operation: 'usePlugin',
            params: { cluster: 'main', name: 'audit' },
          },
        ],
        { enabled: true }
      )
    );
    expect(testState.loadPluginRegistration).not.toHaveBeenCalled();
    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
  });

  it('removes and restores registrations when the admission verdict changes', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );
    expect(testState.loadPluginRegistration).toHaveBeenCalledTimes(1);

    testState.reviews = [authoritativeReview('denied')];
    view.rerender(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toBeEmptyDOMElement()
    );

    testState.reviews = [authoritativeReview('allowed')];
    view.rerender(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );
    expect(testState.loadPluginRegistration).toHaveBeenCalledTimes(1);
  });

  it('does not publish a registration that finishes after permission is revoked', async () => {
    let finishRegistration = () => {};
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    testState.loadPluginRegistration.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishRegistration = () => resolve({ name: 'audit', extensions: [] });
        })
    );
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(testState.loadPluginRegistration).toHaveBeenCalledTimes(1)
    );

    testState.reviews = [authoritativeReview('denied')];
    view.rerender(renderProvider(<Probe />));
    await act(async () => finishRegistration());

    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
  });

  it('hides the previous registration while an admission review is loading', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );

    testState.reviews = [loadingReview];
    view.rerender(renderProvider(<Probe />));

    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
    expect(screen.getByTestId('loading')).toHaveTextContent('yes');
  });

  it('keeps an allowed registration while its review is revalidating', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [
      {
        ...authoritativeReview('allowed'),
        isRevalidating: true,
      },
    ];

    render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );
    expect(screen.getByTestId('loading')).toHaveTextContent('no');
  });

  it('removes an allowed registration when revalidation fails', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );

    testState.reviews = [
      {
        ...authoritativeReview('allowed'),
        error: new Error('review unavailable'),
      },
    ];
    view.rerender(renderProvider(<Probe />));

    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
  });

  it('refreshes descriptors when the authorization revision changes', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(testState.loadPluginDescriptors).toHaveBeenCalledTimes(1)
    );

    act(() =>
      updateAuthorizationReviewRevision('plugin-admission-test-revision')
    );

    await waitFor(() =>
      expect(testState.loadPluginDescriptors).toHaveBeenCalledTimes(2)
    );
  });

  it('does not retain registrations while the cluster changes', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );

    testState.clusterName = 'staging';
    testState.descriptors = [];
    testState.reviews = [];
    view.rerender(renderProvider(<Probe />));

    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
    await waitFor(() =>
      expect(testState.loadPluginDescriptors).toHaveBeenCalledWith('staging')
    );
  });

  it('clears plugins immediately when the authorization session ends', async () => {
    testState.descriptors = [descriptor('audit')];
    testState.reviews = [authoritativeReview('allowed')];
    const view = render(renderProvider(<Probe />));

    await waitFor(() =>
      expect(screen.getByTestId('plugins')).toHaveTextContent('audit')
    );

    view.rerender(renderProvider(<Probe />, 'loggedOut'));

    expect(screen.getByTestId('plugins')).toBeEmptyDOMElement();
  });
});
