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

import { useEffect, useMemo, useRef } from 'react';
import type { FieldValues, Path, UseFormReturn } from 'react-hook-form';
import { useServerFieldErrors } from 'hooks/utils/useServerFieldErrors';
import { renderAuthorizationError } from 'utils/authorization-errors/authorization-errors';
import { focusAuthorizationField } from './authorization-form-error.utils';

interface UseAuthorizationFormErrorOptions<T extends FieldValues> {
  methods: UseFormReturn<T>;
  error: unknown;
  fieldPaths: Array<Path<T>>;
  fieldAliases?: Record<string, Path<T>>;
}

export const useAuthorizationFormError = <T extends FieldValues>({
  methods,
  error,
  fieldPaths,
  fieldAliases,
}: UseAuthorizationFormErrorOptions<T>) => {
  const { setFocus } = methods;
  const { show: showFieldErrors, clear: clearFieldErrors } =
    useServerFieldErrors(methods);
  const stableFieldConfig = useRef({
    key: JSON.stringify({
      fieldPaths,
      fieldAliases: Object.entries(fieldAliases ?? {}).sort(([left], [right]) =>
        left.localeCompare(right)
      ),
    }),
    fieldPaths,
    fieldAliases,
  });
  const fieldConfigKey = JSON.stringify({
    fieldPaths,
    fieldAliases: Object.entries(fieldAliases ?? {}).sort(([left], [right]) =>
      left.localeCompare(right)
    ),
  });
  if (stableFieldConfig.current.key !== fieldConfigKey) {
    stableFieldConfig.current = {
      key: fieldConfigKey,
      fieldPaths,
      fieldAliases,
    };
  }
  const { fieldPaths: stableFieldPaths, fieldAliases: stableFieldAliases } =
    stableFieldConfig.current;
  const authorizationError = useMemo(
    () =>
      error === undefined
        ? undefined
        : renderAuthorizationError(error, stableFieldPaths, stableFieldAliases),
    [error, stableFieldAliases, stableFieldPaths]
  );
  useEffect(() => {
    if (!authorizationError) {
      clearFieldErrors();
      return;
    }
    showFieldErrors(authorizationError.fieldErrors);
    const firstField = authorizationError.fieldErrors[0]?.field;
    if (firstField) {
      const frame = focusAuthorizationField(firstField, setFocus);
      return () => cancelAnimationFrame(frame);
    }
  }, [authorizationError, clearFieldErrors, setFocus, showFieldErrors]);

  return authorizationError;
};
