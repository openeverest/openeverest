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
import { z } from 'zod';
import type {
  SelfAccessReviewAnswer,
  SelfAccessReviewResponse,
} from 'api/self-access-reviews';
import { apiErrorCauseSchema } from 'utils/authorization-schemas/authorization-schemas';
import type { OperationReviewRequest } from './self-access-reviews.types';
import {
  SelfAccessReviewContractError,
  type SelfAccessReviewErrorAnswer,
} from './self-access-reviews.errors';

type SelfAccessReviewCondition =
  HttpApi.components['schemas']['SelfAccessReviewCondition'];
type SelfAccessReviewError =
  HttpApi.components['schemas']['SelfAccessReviewError'];
type SelfAccessReviewCreate =
  HttpApi.components['schemas']['SelfAccessReviewCreate'];

const selfAccessReviewConditionSchema = apiErrorCauseSchema.extend({
  scope: z.enum(['some', 'none']).optional(),
}) satisfies z.ZodType<SelfAccessReviewCondition>;

const selfAccessReviewErrorSchema = z.object({
  reason: z.string(),
  message: z.string(),
  field: z.string().optional(),
}) satisfies z.ZodType<SelfAccessReviewError>;

const selfAccessReviewCreateSchema = z.object({
  mode: z.enum(['full', 'presetOnly', 'none']),
}) satisfies z.ZodType<SelfAccessReviewCreate>;

const selfAccessReviewAnswerSchema = z.union([
  z.object({ id: z.string(), decision: z.literal('allowed') }),
  z.object({
    id: z.string(),
    decision: z.literal('denied'),
    reasons: z.array(apiErrorCauseSchema).min(1),
  }),
  z.object({
    id: z.string(),
    decision: z.literal('conditional'),
    conditions: z.array(selfAccessReviewConditionSchema).min(1),
  }),
  z.object({
    id: z.string(),
    decision: z.literal('error'),
    error: selfAccessReviewErrorSchema,
  }),
  z.object({
    id: z.string(),
    scope: z.enum(['all', 'some', 'none']),
    conditions: z.array(selfAccessReviewConditionSchema).optional(),
    create: selfAccessReviewCreateSchema.optional(),
  }),
]) satisfies z.ZodType<SelfAccessReviewAnswer>;

// Where a known field may appear. Unknown fields are dropped, but a known one
// on the wrong kind of answer contradicts it.
const answerFieldPlacement: Record<string, readonly string[]> = {
  reasons: ['denied'],
  conditions: ['conditional', 'scope'],
  error: ['error'],
  create: ['scope'],
};

const selfAccessReviewEnvelopeSchema = z.object({
  revision: z.string().optional(),
  items: z.array(z.unknown()),
});

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null;

const parseAnswer = (
  value: Record<string, unknown>
): SelfAccessReviewAnswer | SelfAccessReviewContractError => {
  const hasDecision = value.decision !== undefined;
  if (hasDecision === (value.scope !== undefined)) {
    return new SelfAccessReviewContractError(
      `Access review answer "${String(value.id)}" must carry either a decision or a scope`
    );
  }
  const kind = hasDecision ? String(value.decision) : 'scope';
  const misplaced = Object.keys(answerFieldPlacement).find(
    (field) =>
      value[field] !== undefined && !answerFieldPlacement[field].includes(kind)
  );
  if (misplaced !== undefined) {
    return new SelfAccessReviewContractError(
      `Access review answer "${String(value.id)}" carries ${misplaced} on a ${kind} answer`
    );
  }
  const parsed = selfAccessReviewAnswerSchema.safeParse(value);
  return parsed.success
    ? parsed.data
    : new SelfAccessReviewContractError(
        `Malformed access review answer "${String(value.id)}": ${parsed.error.issues
          .map((issue) => `${issue.path.join('.')} ${issue.message}`.trim())
          .join('; ')}`
      );
};

export const stableSelfAccessReviewKey = (request: OperationReviewRequest) =>
  JSON.stringify({
    operation: request.operation,
    params: Object.entries(request.params ?? {}).sort(([left], [right]) =>
      left.localeCompare(right)
    ),
    expand: request.expand,
  });

export const isSelfAccessReviewAnswerError = (
  answer: SelfAccessReviewAnswer
): answer is SelfAccessReviewErrorAnswer => answer.decision === 'error';

export interface ParsedSelfAccessReviewResponse {
  revision: SelfAccessReviewResponse['revision'];
  // Each item asked for, with its answer or why it has none: one malformed
  // answer never takes the others with it.
  answers: Map<string, SelfAccessReviewAnswer | SelfAccessReviewContractError>;
}

export const parseSelfAccessReviewResponse = (
  value: unknown,
  expectedIds: readonly string[]
): ParsedSelfAccessReviewResponse => {
  const envelope = selfAccessReviewEnvelopeSchema.safeParse(value);
  if (!envelope.success) {
    throw new SelfAccessReviewContractError(
      `Malformed self-access review response: ${envelope.error.issues
        .map((issue) =>
          `${issue.path.length > 0 ? issue.path.join('.') : 'response'} ${issue.message}`.trim()
        )
        .join('; ')}`
    );
  }
  const expected = new Set(expectedIds);
  const answers: ParsedSelfAccessReviewResponse['answers'] = new Map();
  envelope.data.items.forEach((item) => {
    if (!isRecord(item) || typeof item.id !== 'string') {
      return;
    }
    if (!expected.has(item.id)) {
      return;
    }
    answers.set(
      item.id,
      answers.has(item.id)
        ? new SelfAccessReviewContractError(
            `Duplicate access review answer "${item.id}"`
          )
        : parseAnswer(item)
    );
  });
  expected.forEach((id) => {
    if (!answers.has(id)) {
      answers.set(
        id,
        new SelfAccessReviewContractError(
          `Missing access review answer for "${id}"`
        )
      );
    }
  });
  return { revision: envelope.data.revision, answers };
};
