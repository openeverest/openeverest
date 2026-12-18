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

import {
  isOperationCreateAvailable,
  isOperationCreateDenied,
  isOperationCreateUnknown,
} from './useOperationReview';
import { useNamespaceOperationReviews } from './useNamespaceOperationReviews';

export const useCreateInstancePreflight = () => {
  const review = useNamespaceOperationReviews(
    (cluster, namespace) => ({
      operation: 'createInstance',
      params: { cluster, namespace },
    }),
    {
      isAvailable: isOperationCreateAvailable,
      isDenied: isOperationCreateDenied,
      isUnknown: isOperationCreateUnknown,
    }
  );

  return {
    preflight: (onAvailable: () => void) =>
      review.preflight((freshReviews) => {
        if (freshReviews.some(isOperationCreateAvailable)) {
          onAvailable();
        }
      }),
    isPreflighting: review.isPreflighting,
    preflightError: review.preflightError,
  };
};
