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

import { resolvePluginIcon } from './plugin-icon';

describe('resolvePluginIcon', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('fetches a proxy icon with authorization and converts it to a data URL', async () => {
    const response = new Response('icon', {
      status: 200,
      headers: { 'Content-Type': 'image/png' },
    });
    vi.spyOn(response, 'blob').mockResolvedValue(
      new Blob(['icon'], { type: 'image/png' })
    );
    const fetch = vi.spyOn(window, 'fetch').mockResolvedValue(response);
    const icon = await resolvePluginIcon(
      '/v1/clusters/prod/plugins/demo/icon.png',
      'prod',
      'demo',
      { Authorization: 'Bearer test' }
    );
    expect(icon).toBe('data:image/png;base64,aWNvbg==');
    expect(fetch).toHaveBeenCalledWith(
      `${window.location.origin}/v1/clusters/prod/plugins/demo/icon.png`,
      { headers: { Authorization: 'Bearer test' }, redirect: 'error' }
    );
  });

  it('never sends credentials for an external or different plugin icon', async () => {
    const fetch = vi.spyOn(window, 'fetch');
    for (const icon of [
      'https://other.example/icon.png',
      '/v1/clusters/prod/plugins/other/icon.png',
      'data:image/png;base64,aWNvbg==',
    ]) {
      expect(await resolvePluginIcon(icon, 'prod', 'demo', {})).toBe(icon);
    }
    expect(fetch).not.toHaveBeenCalled();
  });

  it('reports denied and non-image responses for the caller to use a fallback', async () => {
    const fetch = vi.spyOn(window, 'fetch');
    fetch.mockResolvedValueOnce(new Response(null, { status: 403 }));
    fetch.mockResolvedValueOnce(
      new Response(new Blob(['not an icon'], { type: 'text/plain' }))
    );
    const resolve = () =>
      resolvePluginIcon(
        '/v1/clusters/prod/plugins/demo/icon',
        'prod',
        'demo',
        {}
      );
    await expect(resolve()).rejects.toThrow('403');
    await expect(resolve()).rejects.toThrow('not an image');
  });
});
