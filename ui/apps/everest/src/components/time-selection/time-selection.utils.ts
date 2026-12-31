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

import cronParser from 'cron-parser';
import CronTime from 'cron-time-generator';
import { Messages } from './time-selection.messages';
import {
  AmPM,
  TimeProps,
  TimeSelectionData,
  TimeSelectionFields,
  TimeValue,
  WeekDays,
} from './time-selection.types';
import { TIME_SELECTION_DEFAULTS } from './time-selection.constants';

export const addZeroToSingleDigit = (value: number | undefined) => {
  return value?.toString().padStart(2, '0');
};

export const getTimeText = (
  selectedTime: TimeValue,
  hour: number,
  minute: number,
  amPm: string,
  weekDay: string,
  onDay: number
) => {
  const minuteWithZero = addZeroToSingleDigit(minute);

  if (selectedTime === TimeValue.days) {
    return `${Messages.getTimeText.days} ${hour}:${minuteWithZero}${amPm}.`;
  }
  if (selectedTime === TimeValue.weeks) {
    return `${Messages.getTimeText.weeks} ${weekDay}, ${Messages.at} ${hour}:${minuteWithZero}${amPm}.`;
  }
  if (selectedTime === TimeValue.months) {
    return `${Messages.getTimeText.months} ${onDay} ${Messages.at} ${hour}:${minuteWithZero}${amPm}.`;
  }
  return `${Messages.getTimeText.hours} ${minute}.`;
};

export const getCronExpressionFromFormValues = (
  timeProps: TimeProps
): string => {
  const { minute, hour, amPm, onDay, weekDay, selectedTime, cronExpression } =
    timeProps;

  const parsedMinute = Number(minute);
  const parsedHour = Number(hour);
  const parsedDay = Number(onDay);

  const hour24 =
    amPm === AmPM.PM
      ? parsedHour === 12
        ? parsedHour
        : parsedHour + 12
      : parsedHour === 12
        ? 0
        : parsedHour;

  switch (selectedTime) {
    case TimeValue.hours:
      return CronTime.everyHourAt(parsedMinute);
    case TimeValue.days:
      return CronTime.everyDayAt(hour24, parsedMinute);
    case TimeValue.weeks:
      return CronTime.onSpecificDaysAt([weekDay!], hour24, parsedMinute);
    case TimeValue.months:
      return CronTime.everyMonthOn(parsedDay, hour24, parsedMinute);
    case TimeValue.custom:
      return cronExpression ?? '';
  }
};

const getAmPm = (hour: number): AmPM => (hour >= 12 ? AmPM.PM : AmPM.AM);
const getHour12 = (hour24: number): number =>
  hour24 === 12 || hour24 === 0 ? 12 : hour24 % 12;
const getWeekDayByNumber = (weekDay: number): WeekDays =>
  Object.values(WeekDays)[weekDay];

const getSelectedTime = (
  hour: number,
  dayOfMonth: number,
  dayOfWeek: number
): TimeValue => {
  if (!Number.isNaN(dayOfMonth)) return TimeValue.months;
  if (!Number.isNaN(dayOfWeek)) return TimeValue.weeks;
  if (!Number.isNaN(hour)) return TimeValue.days;
  return TimeValue.hours;
};

export const getFormValuesFromCronExpression = (cron: string) => {
  const parts = cron.replace(/\s+/g, ' ').trim().split(' ');

  if (parts.length !== 5) {
    return TIME_SELECTION_DEFAULTS;
  }

  const cronObj = {
    minute: +parts[0],
    hour: +parts[1],
    dayOfMonth: +parts[2],
    month: +parts[3],
    dayOfWeek: +parts[4],
  };

  // TODO during working on EVEREST-485 move DbWizardFormField and ScheduledFormField to "TimeFields" to avoid duplicating

  return {
    [TimeSelectionFields.minute]: !Number.isNaN(cronObj.minute)
      ? cronObj.minute
      : 0,
    [TimeSelectionFields.hour]: !Number.isNaN(cronObj.hour)
      ? getHour12(cronObj.hour)
      : 12,
    [TimeSelectionFields.amPm]: !Number.isNaN(cronObj.hour)
      ? getAmPm(cronObj.hour)
      : AmPM.AM,
    [TimeSelectionFields.onDay]: !Number.isNaN(cronObj.dayOfMonth)
      ? cronObj.dayOfMonth
      : 1,
    [TimeSelectionFields.weekDay]: !Number.isNaN(cronObj.dayOfWeek)
      ? getWeekDayByNumber(cronObj.dayOfWeek)
      : WeekDays.Mo,
    [TimeSelectionFields.selectedTime]: getSelectedTime(
      cronObj.hour,
      cronObj.dayOfMonth,
      cronObj.dayOfWeek
    ),
  };
};

// The time fields fall back to defaults for the parts of a cron they can't
// hold, so they are used only when they write the very same cron back.
export const getTimeSelectionFromCron = (cron: string): TimeSelectionData => {
  const timeFields = getFormValuesFromCronExpression(cron);
  const { weekDay = TIME_SELECTION_DEFAULTS.weekDay } = timeFields;

  if (getCronExpressionFromFormValues({ ...timeFields, weekDay }) === cron) {
    return timeFields;
  }
  return {
    ...timeFields,
    weekDay,
    selectedTime: TimeValue.custom,
    cronExpression: cron,
  };
};

// cron-parser also reads `L`, `#` and the weekday 7, which a standard cron
// doesn't have.
const hasNonStandardDays = (dayOfMonth: string, dayOfWeek: string) =>
  /L/i.test(dayOfMonth) || /L|#|(^|[,-])7/i.test(dayOfWeek);

export const isStandardCron = (cron: string): boolean => {
  const fields = cron.trim().split(/\s+/);
  if (fields.length !== 5 || hasNonStandardDays(fields[2], fields[4])) {
    return false;
  }
  try {
    // Parsing alone accepts a date that never comes, like February 30.
    cronParser.parseExpression(cron, { tz: 'UTC' }).next();
    return true;
  } catch {
    return false;
  }
};
