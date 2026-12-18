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

import type { AuthzGen, HttpApi } from '@generated/api-types';
import { api } from './api';

export type SelfAccessReviewRequest =
  HttpApi.components['schemas']['SelfAccessReviewRequest'];
export type RawSelfAccessReviewResponse =
  HttpApi.components['schemas']['SelfAccessReview'];
export type SelfAccessReviewItem =
  HttpApi.components['schemas']['SelfAccessReviewItem'];
export type SelfAccessReviewAnswer = AuthzGen.ReviewAnswer;
// One review question: an operation and the params that key it.
export type OperationReviewRequest = {
  [O in AuthzGen.ReviewOperation]: {
    operation: O;
    params?: AuthzGen.ReviewParams[O];
  };
}[AuthzGen.ReviewOperation];
export type SelfAccessReviewResponse = Omit<
  RawSelfAccessReviewResponse,
  'items'
> & {
  items: SelfAccessReviewAnswer[];
};

export const createSelfAccessReview = async (
  request: SelfAccessReviewRequest,
  signal?: AbortSignal
): Promise<RawSelfAccessReviewResponse> => {
  const { data } = await api.post<RawSelfAccessReviewResponse>(
    '/self-access-reviews',
    request,
    {
      signal,
      disableNotifications: true,
    }
  );
  return data;
};
