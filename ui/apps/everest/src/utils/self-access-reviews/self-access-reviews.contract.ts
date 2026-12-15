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
  SelfAccessReviewAnswer,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import type { OperationReviewRequest } from './self-access-reviews.types';
import { SelfAccessReviewContractError } from './self-access-reviews.errors';

export const stableSelfAccessReviewKey = (request: OperationReviewRequest) =>
  JSON.stringify({
    operation: request.operation,
    params: Object.entries(request.params ?? {}).sort(([left], [right]) =>
      left.localeCompare(right)
    ),
    expand: request.expand,
  });

export const isSelfAccessReviewAnswerError = (answer: SelfAccessReviewAnswer) =>
  answer.decision === 'error';

type CreateMetadata = NonNullable<
  SelfAccessReviewResponse['items'][number]['create']
>;

const validateCreateMetadata = (id: string, create: CreateMetadata) => {
  if (!['full', 'presetOnly', 'none'].includes(create.mode)) {
    throw new SelfAccessReviewContractError(
      `Unknown create mode for access review answer "${id}"`
    );
  }
  if (create.mode === 'none') {
    if (create.names !== undefined || create.patterns !== undefined) {
      throw new SelfAccessReviewContractError(
        `Create mode "none" for access review answer "${id}" must not contain name rules`
      );
    }
    return;
  }
  if (create.names === undefined) {
    throw new SelfAccessReviewContractError(
      `Create metadata for access review answer "${id}" must contain name availability`
    );
  }
  if (!['any', 'restricted'].includes(create.names)) {
    throw new SelfAccessReviewContractError(
      `Unknown create name availability for access review answer "${id}"`
    );
  }
  if (create.names === 'any' && create.patterns !== undefined) {
    throw new SelfAccessReviewContractError(
      `Create metadata with any name for access review answer "${id}" must not contain patterns`
    );
  }
  if (
    create.names === 'restricted' &&
    (!create.patterns?.length ||
      create.patterns.some((pattern) => pattern.length === 0))
  ) {
    throw new SelfAccessReviewContractError(
      `Restricted create metadata for access review answer "${id}" must contain name patterns`
    );
  }
};

export function validateSelfAccessReviewAnswer(
  answer: SelfAccessReviewResponse['items'][number],
  expectedIds: Set<string>
): asserts answer is SelfAccessReviewAnswer {
  if (!expectedIds.delete(answer.id)) {
    throw new SelfAccessReviewContractError(
      `Unexpected or duplicate access review answer "${answer.id}"`
    );
  }
  const hasDecision = answer.decision !== undefined;
  const hasScope = answer.scope !== undefined;
  if (hasDecision === hasScope) {
    throw new SelfAccessReviewContractError(
      `Access review answer "${answer.id}" must contain exactly one of decision or scope`
    );
  }
  if (
    answer.decision !== undefined &&
    !['allowed', 'denied', 'conditional', 'error'].includes(answer.decision)
  ) {
    throw new SelfAccessReviewContractError(
      `Unknown access review decision for "${answer.id}"`
    );
  }
  if (
    answer.scope !== undefined &&
    !['all', 'some', 'none'].includes(answer.scope)
  ) {
    throw new SelfAccessReviewContractError(
      `Unknown access review scope for "${answer.id}"`
    );
  }
  if (
    answer.decision === 'allowed' &&
    (answer.reasons || answer.conditions || answer.create || answer.error)
  ) {
    throw new SelfAccessReviewContractError(
      `Allowed access review answer "${answer.id}" must not contain denial details`
    );
  }
  if (answer.decision === 'denied') {
    if (!answer.reasons?.length) {
      throw new SelfAccessReviewContractError(
        `Denied access review answer "${answer.id}" must contain reasons`
      );
    }
    if (answer.conditions || answer.create || answer.error) {
      throw new SelfAccessReviewContractError(
        `Denied access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.decision === 'conditional') {
    if (!answer.conditions?.length) {
      throw new SelfAccessReviewContractError(
        `Conditional access review answer "${answer.id}" must contain conditions`
      );
    }
    if (answer.reasons || answer.create || answer.error) {
      throw new SelfAccessReviewContractError(
        `Conditional access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.decision === 'error') {
    if (!answer.error) {
      throw new SelfAccessReviewContractError(
        `Error access review answer "${answer.id}" must contain an error`
      );
    }
    if (answer.reasons || answer.conditions || answer.create) {
      throw new SelfAccessReviewContractError(
        `Error access review answer "${answer.id}" must not contain unrelated details`
      );
    }
  }
  if (answer.scope !== undefined && (answer.reasons || answer.error)) {
    throw new SelfAccessReviewContractError(
      `Scope access review answer "${answer.id}" must not contain decision details`
    );
  }
  if (answer.scope !== undefined && answer.create !== undefined) {
    validateCreateMetadata(answer.id, answer.create);
  }
}
