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

import type { AuthzGen } from '@generated/api-types';
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewRequest,
} from 'api/self-access-reviews';

export type OperationReviewRequest = {
  [O in AuthzGen.ReviewOperation]: {
    operation: O;
    params?: AuthzGen.ReviewParams[O];
    expand?: string;
  };
}[AuthzGen.ReviewOperation];

export type SelfAccessReviewTransport = (
  request: SelfAccessReviewRequest,
  signal: AbortSignal
) => Promise<unknown>;

// An answer holds for the revision it was answered from (spec 013 §4.10).
export interface SelfAccessReviewResult {
  answer: SelfAccessReviewAnswer;
  revision?: string;
}

export interface SelfAccessReviewClientOptions {
  transport: SelfAccessReviewTransport;
  getSessionGeneration: () => number;
  // Called as a request leaves; publishes the revision of its response.
  trackRevision?: () => (revision: string | undefined) => void;
  maxItems?: number;
  maxExpands?: number;
  requestTimeoutMs?: number;
  wait?: (milliseconds: number) => Promise<void>;
}
