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

import { useCallback, useLayoutEffect, useRef, useState } from 'react';
import {
  get,
  useFormState,
  type FieldValues,
  type Path,
  type UseFormReturn,
} from 'react-hook-form';

export interface ServerFieldError<T extends FieldValues> {
  field: Path<T>;
  message: string;
}

interface ShownServerFieldError<T extends FieldValues>
  extends ServerFieldError<T> {
  rejectedValue: string;
}

const SERVER_ERROR_TYPE = 'server';

const serializeValue = (value: unknown) => JSON.stringify(value) ?? '';

// A server error is not part of the resolver, so any validation that rebuilds
// the errors, such as `trigger()` without field names, erases it. This hook
// keeps each error shown while its field still holds the value the server
// rejected; editing the field, `clear()` or the next `show()` drops it.
export const useServerFieldErrors = <T extends FieldValues>({
  control,
  getValues,
  setError,
  clearErrors,
}: Pick<
  UseFormReturn<T>,
  'control' | 'getValues' | 'setError' | 'clearErrors'
>) => {
  const formState = useFormState({ control });
  const [shownErrors, setShownErrors] = useState<
    Array<ShownServerFieldError<T>>
  >([]);
  const appliedFields = useRef<Array<Path<T>>>([]);

  const show = useCallback(
    (fieldErrors: Array<ServerFieldError<T>>) =>
      setShownErrors(
        fieldErrors.map((fieldError) => ({
          ...fieldError,
          rejectedValue: serializeValue(getValues(fieldError.field)),
        }))
      ),
    [getValues]
  );

  const clear = useCallback(() => setShownErrors([]), []);

  // Keyed on `formState`, not `errors`: react-hook-form updates `errors` in
  // place, so only the form state object changes when an error is erased.
  useLayoutEffect(() => {
    const { errors } = formState;
    const stillRejected = shownErrors.filter(
      ({ field, rejectedValue }) =>
        serializeValue(getValues(field)) === rejectedValue
    );
    const stillRejectedFields = stillRejected.map(({ field }) => field);
    const releasedFields = appliedFields.current.filter(
      (field) =>
        !stillRejectedFields.includes(field) &&
        get(errors, field)?.type === SERVER_ERROR_TYPE
    );
    appliedFields.current = stillRejectedFields;
    if (releasedFields.length > 0) {
      clearErrors(releasedFields);
    }
    stillRejected.forEach(({ field, message }) => {
      const shown = get(errors, field);
      if (shown?.type !== SERVER_ERROR_TYPE || shown.message !== message) {
        setError(field, { type: SERVER_ERROR_TYPE, message });
      }
    });
    if (stillRejected.length !== shownErrors.length) {
      setShownErrors(stillRejected);
    }
  }, [clearErrors, formState, getValues, setError, shownErrors]);

  return { show, clear };
};
