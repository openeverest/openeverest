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

import type {
  FieldErrors,
  FieldValues,
  Path,
  UseFormSetFocus,
} from 'react-hook-form';

const collectErrorTypes = (value: unknown): string[] => {
  if (Array.isArray(value)) {
    return value.flatMap(collectErrorTypes);
  }
  if (typeof value !== 'object' || value === null) {
    return [];
  }
  if ('type' in value && typeof value.type === 'string') {
    return [value.type];
  }
  return Object.values(value).flatMap(collectErrorTypes);
};

export const hasOnlyServerErrors = (errors: FieldErrors) => {
  const types = collectErrorTypes(errors);
  return types.length > 0 && types.every((type) => type === 'server');
};

const findFieldAnchor = (field: string) =>
  Array.from(
    document.querySelectorAll<HTMLElement>('[data-authorization-field]')
  ).find((element) => element.dataset.authorizationField === field);

export const focusAuthorizationField = <T extends FieldValues>(
  field: Path<T>,
  setFocus: UseFormSetFocus<T>,
  afterFocus?: () => void
) =>
  requestAnimationFrame(() => {
    setFocus(field);
    const anchor = findFieldAnchor(field);
    if (
      anchor &&
      document.activeElement !== anchor &&
      !anchor.contains(document.activeElement)
    ) {
      anchor.focus();
      anchor.scrollIntoView?.({ block: 'center' });
    }
    afterFocus?.();
  });
