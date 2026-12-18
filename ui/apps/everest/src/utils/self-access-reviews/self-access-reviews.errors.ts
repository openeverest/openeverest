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

import type { SelfAccessReviewAnswer } from 'api/self-access-reviews';

export class SelfAccessReviewContractError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SelfAccessReviewContractError';
  }
}

export class SelfAccessReviewSessionError extends Error {
  constructor() {
    super('The access review belonged to a previous session');
    this.name = 'SelfAccessReviewSessionError';
  }
}

export type SelfAccessReviewErrorAnswer = SelfAccessReviewAnswer & {
  decision: 'error';
  error: NonNullable<SelfAccessReviewAnswer['error']>;
};

export class SelfAccessReviewAnswerError extends Error {
  readonly answer: SelfAccessReviewErrorAnswer;
  readonly revision: string | undefined;
  readonly retryable: boolean;
  readonly retryOnRevisionChange: boolean;

  constructor(answer: SelfAccessReviewErrorAnswer, revision?: string) {
    super(answer.error.message);
    this.name = 'SelfAccessReviewAnswerError';
    this.answer = answer;
    this.revision = revision;
    this.retryable =
      answer.error.reason !== 'InvalidRequest' &&
      answer.error.reason !== 'NotImplemented';
    this.retryOnRevisionChange = answer.error.reason === 'NotImplemented';
  }
}

export class SelfAccessReviewTimeoutError extends Error {
  constructor() {
    super('Authorization review request timed out');
    this.name = 'SelfAccessReviewTimeoutError';
  }
}
