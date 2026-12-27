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

import type { KeyValueEntry } from './key-value-summary.types';

// YAML reads a plain `true`, `no` or `~` as something other than text.
const NOT_PLAIN_TEXT = /^(true|false|null|yes|no|on|off|y|n|~)$/i;
const PLAIN_KEY = /^[A-Za-z_][A-Za-z0-9_./-]*$/;
// JSON leaves these as they are; YAML rejects them or reads them as a line break.
const NOT_YAML_SAFE = /[\u007f-\u009f\u2028\u2029\ufffe\uffff]/g;

const toQuoted = (text: string): string =>
  JSON.stringify(text).replace(
    NOT_YAML_SAFE,
    (char) => `\\u${char.charCodeAt(0).toString(16).padStart(4, '0')}`
  );

const toYamlKey = (key: string): string =>
  PLAIN_KEY.test(key) && !NOT_PLAIN_TEXT.test(key) ? key : toQuoted(key);

// The entries as the lines of a YAML map, or of a YAML list when they have no
// key, ready for a manifest. Quote strings so "8080" stays distinct from 8080.
export const toYamlLines = (entries: KeyValueEntry[]): string =>
  entries
    .map(({ key, value }) => {
      const scalar =
        typeof value === 'number' ? String(value) : toQuoted(value);
      return key === undefined ? `- ${scalar}` : `${toYamlKey(key)}: ${scalar}`;
    })
    .join('\n');
