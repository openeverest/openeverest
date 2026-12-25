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

import type { FieldValues, Path, UseFormReturn } from 'react-hook-form';
import { AuthorizationErrorAlert } from './authorization-error-alert';
import { useAuthorizationFormError } from './useAuthorizationFormError';

interface AuthorizationFormErrorProps<T extends FieldValues> {
  methods: UseFormReturn<T>;
  error: unknown;
  fieldPaths: Array<Path<T>>;
  fieldAliases?: Record<string, Path<T>>;
  title?: string;
}

export const AuthorizationFormError = <T extends FieldValues>({
  methods,
  error,
  fieldPaths,
  fieldAliases,
  title,
}: AuthorizationFormErrorProps<T>) => {
  const authorizationError = useAuthorizationFormError({
    methods,
    error,
    fieldPaths,
    fieldAliases,
  });
  return (
    <AuthorizationErrorAlert
      messages={authorizationError?.messages ?? []}
      title={title}
    />
  );
};
