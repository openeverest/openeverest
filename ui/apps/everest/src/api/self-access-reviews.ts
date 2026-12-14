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

import type { HttpApi } from '@generated/api-types';
import { api } from './api';

export type SelfAccessReviewRequest =
  HttpApi.components['schemas']['SelfAccessReviewRequest'];
export type SelfAccessReviewResponse =
  HttpApi.components['schemas']['SelfAccessReview'];
export type SelfAccessReviewItem =
  HttpApi.components['schemas']['SelfAccessReviewItem'];
type GeneratedSelfAccessReviewAnswer =
  HttpApi.components['schemas']['SelfAccessReviewAnswer'];
type SelfAccessReviewAnswerBase = Omit<
  GeneratedSelfAccessReviewAnswer,
  'conditions' | 'create' | 'decision' | 'error' | 'reasons' | 'scope'
>;
export type SelfAccessReviewAnswer =
  | (SelfAccessReviewAnswerBase & {
      decision: 'allowed';
      scope?: never;
      create?: never;
      reasons?: never;
      conditions?: never;
      error?: never;
    })
  | (SelfAccessReviewAnswerBase & {
      decision: 'denied';
      scope?: never;
      create?: never;
      reasons: NonNullable<GeneratedSelfAccessReviewAnswer['reasons']>;
      conditions?: never;
      error?: never;
    })
  | (SelfAccessReviewAnswerBase & {
      decision: 'conditional';
      scope?: never;
      create?: never;
      reasons?: never;
      conditions: NonNullable<GeneratedSelfAccessReviewAnswer['conditions']>;
      error?: never;
    })
  | (SelfAccessReviewAnswerBase & {
      decision: 'error';
      scope?: never;
      create?: never;
      reasons?: never;
      conditions?: never;
      error: NonNullable<GeneratedSelfAccessReviewAnswer['error']>;
    })
  | (SelfAccessReviewAnswerBase & {
      decision?: never;
      scope: NonNullable<GeneratedSelfAccessReviewAnswer['scope']>;
      create?: GeneratedSelfAccessReviewAnswer['create'];
      reasons?: never;
      conditions?: GeneratedSelfAccessReviewAnswer['conditions'];
      error?: never;
    });

export const createSelfAccessReview = async (
  request: SelfAccessReviewRequest,
  signal?: AbortSignal
): Promise<SelfAccessReviewResponse> => {
  const { data } = await api.post<SelfAccessReviewResponse>(
    '/self-access-reviews',
    request,
    {
      signal,
      disableNotifications: true,
    }
  );
  return data;
};
