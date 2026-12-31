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

import { isStandardCron } from './time-selection.utils';

describe('isStandardCron', () => {
  it.each([
    '0 2 * * *',
    '*/15 1-5 * * 1-5',
    '0 2 1,15 * *',
    '0 2 * JUL SUN',
    '0 0 29 2 *',
  ])('accepts "%s"', (cron) => {
    expect(isStandardCron(cron)).toBe(true);
  });

  it.each([
    '',
    '@daily',
    '0 2 * *',
    '0 0 2 * * *',
    '60 2 * * *',
    '0 24 * * *',
    '0 2 30 2 *',
    '0 2 L * *',
    '0 2 * * 1-7',
    '0 2 * * 5L',
    '0 2 * * 1#2',
  ])('refuses "%s"', (cron) => {
    expect(isStandardCron(cron)).toBe(false);
  });
});
