// everest
// Copyright (C) 2023 Percona LLC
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
export const Messages = {
  onMinute: 'on minute',
  minutes: 'minutes',
  on: 'on',
  onDay: 'on day',
  at: 'at',
  am: 'AM',
  pm: 'PM',
  notAvailable:
    'Some time slots are not available due to operator limitations.',
  help: 'Help',
  infoText: (value: string) =>
    `Everest will create a backup of your instance every ${value}`,
  cronExpression: {
    label: 'Cron expression',
    helperText:
      'Minute, hour, day of month, month and day of week. For example, 0 2 * * 1-5 runs at 2:00 AM on weekdays.',
    invalid:
      'Enter a five-field cron expression, for example 0 2 * * 1-5. Days of the week are 0-6, where 0 is Sunday, or SUN-SAT.',
  },
  getTimeText: {
    hours: 'hour, starting at minute',
    days: 'day, at',
    weeks: 'week on',
    months: 'month, on day',
  },
};
