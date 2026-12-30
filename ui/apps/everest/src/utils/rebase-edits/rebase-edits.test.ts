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

import { rebaseEdits } from './rebase-edits';

describe('rebaseEdits', () => {
  it('writes and removes only what was edited', () => {
    expect(
      rebaseEdits({
        base: { cpu: '1', replicas: 3, monitoring: { interval: 30 } },
        edited: { cpu: '2', replicas: 3 },
        latest: { cpu: '1', replicas: 5, monitoring: { interval: 30 }, x: 1 },
      })
    ).toEqual({ rebased: { cpu: '2', replicas: 5, x: 1 }, conflicts: [] });
  });

  it('merges maps by key, whatever the key looks like', () => {
    expect(
      rebaseEdits<Record<string, unknown>>({
        base: { labels: { 'app.io/team': 'a' } },
        edited: { labels: { 'app.io/team': 'b' } },
        latest: { labels: { 'app.io/team': 'a', 'app.io/env': 'dev' } },
      })
    ).toEqual({
      rebased: { labels: { 'app.io/team': 'b', 'app.io/env': 'dev' } },
      conflicts: [],
    });
  });

  it('formats qualified keys in conflict paths as literal API keys', () => {
    expect(
      rebaseEdits({
        base: { spec: { resources: { limits: { 'nvidia.com/gpu': 2 } } } },
        edited: { spec: { resources: { limits: { 'nvidia.com/gpu': 4 } } } },
        latest: { spec: { resources: { limits: { 'nvidia.com/gpu': 8 } } } },
      }).conflicts
    ).toEqual(["spec.resources.limits['nvidia.com/gpu']"]);
  });

  it.each<[string, unknown, unknown, unknown]>([
    ['a value', 1, 2, 3],
    ['a list', ['a'], ['a', 'b'], ['a', 'c']],
    ['a removed value', { b: 1 }, undefined, { b: 2 }],
    ['a value removed in latest', { b: 1 }, { b: 2 }, undefined],
  ])('reports %s changed on both sides', (_case, base, edited, latest) => {
    expect(
      rebaseEdits<Record<string, unknown>>({
        base: { a: base },
        edited: { a: edited },
        latest: { a: latest },
      }).conflicts
    ).toEqual(['a']);
  });

  it('does not report both sides changing a value to the same one', () => {
    expect(
      rebaseEdits({ base: { a: 1 }, edited: { a: 2 }, latest: { a: 2 } })
    ).toEqual({ rebased: { a: 2 }, conflicts: [] });
  });
});
