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

import { useEffect, useMemo } from 'react';
import type { FieldValues, Path, UseFormReturn } from 'react-hook-form';
import { renderAuthorizationError } from 'utils/authorization-errors/authorization-errors';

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
  const { clearErrors, setError, setFocus } = methods;
  const authorizationError = useMemo(
    () =>
      error === undefined
        ? undefined
        : renderAuthorizationError(error, fieldPaths, fieldAliases),
    [error, fieldAliases, fieldPaths]
  );

  useEffect(() => {
    if (!authorizationError) {
      return;
    }
    clearErrors();
    authorizationError.fieldErrors.forEach(({ field, message }) => {
      setError(field, { type: 'server', message });
    });
    const firstField = authorizationError.fieldErrors[0]?.field;
    if (firstField) {
      requestAnimationFrame(() => setFocus(firstField));
    }
  }, [authorizationError, clearErrors, setError, setFocus]);

  return authorizationError;
};
