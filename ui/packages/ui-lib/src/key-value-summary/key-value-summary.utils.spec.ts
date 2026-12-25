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

import { toYamlLines } from './key-value-summary.utils';

it('quotes values, so text that looks like a boolean or a number stays text', () => {
  expect(
    toYamlLines([
      { key: 'internal', value: 'true' },
      { key: 'port', value: '8080' },
      { key: 'empty', value: '' },
    ])
  ).toBe('internal: "true"\nport: "8080"\nempty: ""');
});

it('escapes what would end a quoted value', () => {
  expect(toYamlLines([{ key: 'note', value: 'say "hi"\\now\nnext' }])).toBe(
    'note: "say \\"hi\\"\\\\now\\nnext"'
  );
});

it('quotes a key YAML would not read as plain text', () => {
  expect(
    toYamlLines([
      { key: 'example.com/team-a_b', value: 'db' },
      { key: 'yes', value: '1' },
      { key: '8080', value: 'http' },
      { key: 'a: b', value: 'c' },
    ])
  ).toBe('example.com/team-a_b: "db"\n"yes": "1"\n"8080": "http"\n"a: b": "c"');
});

it('escapes characters a YAML parser rejects or reads as a line break', () => {
  expect(toYamlLines([{ key: 'note', value: 'a\u0085b\u2028c\u007f' }])).toBe(
    'note: "a\\u0085b\\u2028c\\u007f"'
  );
});

it('writes entries without a key as the items of a list', () => {
  expect(
    toYamlLines([
      { value: '10.0.0.0/8' },
      { value: 'true' },
      { value: 0 },
      { value: '0' },
    ])
  ).toBe('- "10.0.0.0/8"\n- "true"\n- 0\n- "0"');
});
