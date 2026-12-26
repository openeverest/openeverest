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
import { getFormValuesFromCronExpression } from 'components/time-selection/time-selection.utils';
import { getTimeSelectionPreviewMessage } from './database.preview.messages';

describe('getTimeSelectionPreviewMessage', () => {
  it.each([
    ['30 * * * *', 'Every hour at minute 30 UTC'],
    ['0 1 * * *', 'Daily at 1:00 AM UTC'],
    ['5 18 * * 5', 'Weekly on Fridays at 6:05 PM UTC'],
    ['0 0 10 * *', 'Monthly on day 10 at 12:00 AM UTC'],
  ])('says that the time of %s is in UTC', (cron, expected) => {
    expect(
      getTimeSelectionPreviewMessage(getFormValuesFromCronExpression(cron))
    ).toBe(expected);
  });
});
