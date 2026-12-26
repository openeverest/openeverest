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

import { describe, expect, it } from 'vitest';
import { canFormRepresentCron } from './time-selection.utils';

describe('canFormRepresentCron', () => {
  it.each([
    ['hourly', '15 * * * *'],
    ['daily', '30 14 * * *'],
    ['daily at midnight', '0 0 * * *'],
    ['daily at noon', '0 12 * * *'],
    ['weekly', '0 2 * * 1'],
    ['weekly on Sunday', '0 2 * * 0'],
    ['monthly', '0 2 31 * *'],
    ['zero-padded', '05 02 * * *'],
    ['spaced unevenly', ' 0  2 * * * '],
  ])('accepts a cron that is %s', (_, cron) => {
    expect(canFormRepresentCron(cron)).toBe(true);
  });

  it.each([
    ['a step in hours', '0 */6 * * *'],
    ['a step in minutes', '*/15 * * * *'],
    ['every minute', '* * * * *'],
    ['a list of hours', '0 2,14 * * *'],
    ['a range of weekdays', '0 2 * * 1-5'],
    ['a weekday name', '0 2 * * SUN'],
    ['a weekday out of range', '0 2 * * 7'],
    ['a month', '0 2 1 1 *'],
    ['a month without a day', '0 2 * 1 *'],
    ['both a day and a weekday', '0 2 1 * 1'],
    ['a day without an hour', '0 * 1 * *'],
    ['the last day of the month', '0 2 L * *'],
    ['a macro', '@daily'],
    ['a time zone', 'TZ=UTC 0 2 * * *'],
  ])('rejects a cron that has %s', (_, cron) => {
    expect(canFormRepresentCron(cron)).toBe(false);
  });
});
