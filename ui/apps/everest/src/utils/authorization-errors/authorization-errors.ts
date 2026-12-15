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

import { isAxiosError } from 'axios';
import type { HttpApi } from '@generated/api-types';
import type {
  AuthorizationError,
  ForbiddenCause,
  MappedAuthorizationError,
  RenderedAuthorizationError,
} from './authorization-errors.types';
import { Messages } from './authorization-errors.messages';

type ForbiddenError = HttpApi.components['schemas']['ForbiddenError'];
type PermissionRequirement =
  HttpApi.components['schemas']['PermissionRequirement'];

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null;

const hasStringProperties = (value: Record<string, unknown>) =>
  ['reason', 'message', 'field'].every(
    (key) => value[key] === undefined || typeof value[key] === 'string'
  );

const isPermissionRequirement = (
  value: unknown
): value is PermissionRequirement =>
  isRecord(value) &&
  typeof value.resource === 'string' &&
  typeof value.action === 'string' &&
  typeof value.cluster === 'string' &&
  (value.namespace === undefined || typeof value.namespace === 'string') &&
  (value.name === undefined || typeof value.name === 'string');

const isForbiddenCause = (value: unknown): value is ForbiddenCause =>
  isRecord(value) &&
  typeof value.reason === 'string' &&
  hasStringProperties(value) &&
  (value.required === undefined ||
    (Array.isArray(value.required) &&
      value.required.every(isPermissionRequirement)));

const parseCauses = (value: unknown) => {
  if (!Array.isArray(value)) {
    return { causes: [], malformedCauseCount: 0 };
  }
  const causes = value.filter(isForbiddenCause);
  return {
    causes,
    malformedCauseCount: value.length - causes.length,
  };
};

export const parseAuthorizationError = (
  error: unknown
): AuthorizationError | undefined => {
  if (!isAxiosError<ForbiddenError>(error) || error.response?.status !== 403) {
    return undefined;
  }

  const data = error.response.data;
  const { causes, malformedCauseCount } = parseCauses(data?.causes);
  return {
    message:
      typeof data?.message === 'string' && data.message
        ? data.message
        : undefined,
    causes,
    malformedCauseCount,
    structured: data?.reason === 'Forbidden' && causes.length > 0,
  };
};

const normalizePath = (path: string) =>
  path.replaceAll(/\.?\[([^\]]+)\]/g, '.$1').replace(/^\./, '');

const isPathWithin = (candidate: string, field: string) =>
  candidate === field || candidate.startsWith(`${field}.`);

export const mapAuthorizationErrorFields = <Field extends string>(
  error: AuthorizationError,
  fieldPaths: Field[],
  aliases: Record<string, Field> = {}
): MappedAuthorizationError<Field> => {
  const normalizedFields = fieldPaths.map((field) => ({
    field,
    normalized: normalizePath(field),
  }));
  const fieldErrors: MappedAuthorizationError<Field>['fieldErrors'] = [];
  const unmappedCauses: ForbiddenCause[] = [];

  for (const cause of error.causes) {
    if (!cause.field) {
      unmappedCauses.push(cause);
      continue;
    }

    const causeField = cause.field;
    const alias = Object.entries(aliases)
      .filter(([apiField]) =>
        isPathWithin(normalizePath(causeField), normalizePath(apiField))
      )
      .sort(([left], [right]) => right.length - left.length)[0];
    const aliasedField = alias
      ? `${alias[1]}${causeField.slice(alias[0].length)}`
      : causeField;
    const normalizedCause = normalizePath(aliasedField);
    const match = normalizedFields
      .filter(({ normalized }) => isPathWithin(normalizedCause, normalized))
      .sort(
        (left, right) => right.normalized.length - left.normalized.length
      )[0];

    if (match) {
      fieldErrors.push({ field: match.field, cause });
    } else {
      unmappedCauses.push(cause);
    }
  }

  return {
    fieldErrors,
    unmappedCauses,
    message: error.message,
  };
};

const describeRequirement = ({
  resource,
  action,
  cluster,
  namespace,
  name,
}: PermissionRequirement) => {
  const object = [cluster, namespace, name].filter(Boolean).join('/');
  return `${action} on ${resource} ${object}`;
};

const describeCause = (cause: ForbiddenCause) => {
  if (cause.message) {
    return cause.message;
  }
  if (cause.required?.length) {
    return Messages.missingPermissions(cause.required.map(describeRequirement));
  }
  return cause.field ? Messages.invalidField() : Messages.forbidden;
};

export const renderAuthorizationError = <Field extends string>(
  error: unknown,
  fieldPaths: Field[],
  aliases: Record<string, Field> = {}
): RenderedAuthorizationError<Field> | undefined => {
  const parsed = parseAuthorizationError(error);
  if (!parsed) {
    return undefined;
  }
  const mapped = mapAuthorizationErrorFields(parsed, fieldPaths, aliases);
  const messages = mapped.unmappedCauses.map(describeCause);
  if (!parsed.structured) {
    messages.unshift(mapped.message ?? Messages.forbidden);
  }
  if (parsed.malformedCauseCount > 0) {
    messages.push(Messages.incomplete);
  }
  const fieldMessages = new Map<Field, string[]>();
  mapped.fieldErrors.forEach(({ field, cause }) => {
    fieldMessages.set(field, [
      ...(fieldMessages.get(field) ?? []),
      describeCause(cause),
    ]);
  });
  return {
    fieldErrors: Array.from(fieldMessages, ([field, causes]) => ({
      field,
      message: Array.from(new Set(causes)).join(' '),
    })),
    messages: Array.from(new Set(messages)),
  };
};
