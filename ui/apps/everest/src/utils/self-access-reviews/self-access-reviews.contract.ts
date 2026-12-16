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
import type { OperationReviewRequest } from './self-access-reviews.types';
import {
  SelfAccessReviewContractError,
  type SelfAccessReviewErrorAnswer,
} from './self-access-reviews.errors';

type PermissionRequirement =
  HttpApi.components['schemas']['PermissionRequirement'];
type APIErrorCause = HttpApi.components['schemas']['APIErrorCause'];
type SelfAccessReviewCondition =
  HttpApi.components['schemas']['SelfAccessReviewCondition'];
type SelfAccessReviewError =
  HttpApi.components['schemas']['SelfAccessReviewError'];
type SelfAccessReviewCreate =
  HttpApi.components['schemas']['SelfAccessReviewCreate'];

const permissionRequirementSchema = z
  .object({
    resource: z.string(),
    action: z.string(),
    cluster: z.string(),
    namespace: z.string().optional(),
    name: z.string().optional(),
  })
  .strict() satisfies z.ZodType<PermissionRequirement>;

const apiErrorCauseSchema = z
  .object({
    reason: z.string().optional(),
    message: z.string().optional(),
    field: z.string().optional(),
    required: z.array(permissionRequirementSchema).optional(),
  })
  .strict() satisfies z.ZodType<APIErrorCause>;

const selfAccessReviewConditionSchema = apiErrorCauseSchema
  .extend({
    scope: z.enum(['some', 'none']).optional(),
  })
  .strict() satisfies z.ZodType<SelfAccessReviewCondition>;

const selfAccessReviewErrorSchema = z
  .object({
    reason: z.string(),
    message: z.string(),
    field: z.string().optional(),
  })
  .strict() satisfies z.ZodType<SelfAccessReviewError>;

const selfAccessReviewCreateSchema = z
  .object({
    mode: z.enum(['full', 'presetOnly', 'none']),
  })
  .strict() satisfies z.ZodType<SelfAccessReviewCreate>;

const selfAccessReviewAnswerSchema = z.union([
  z
    .object({
      id: z.string(),
      decision: z.literal('allowed'),
    })
    .strict(),
  z
    .object({
      id: z.string(),
      decision: z.literal('denied'),
      reasons: z.array(apiErrorCauseSchema).min(1),
    })
    .strict(),
  z
    .object({
      id: z.string(),
      decision: z.literal('conditional'),
      conditions: z.array(selfAccessReviewConditionSchema).min(1),
    })
    .strict(),
  z
    .object({
      id: z.string(),
      decision: z.literal('error'),
      error: selfAccessReviewErrorSchema,
    })
    .strict(),
  z
    .object({
      id: z.string(),
      scope: z.enum(['all', 'some', 'none']),
      conditions: z.array(selfAccessReviewConditionSchema).optional(),
      create: selfAccessReviewCreateSchema.optional(),
    })
    .strict(),
]) satisfies z.ZodType<SelfAccessReviewAnswer>;

const selfAccessReviewResponseSchema = z
  .object({
    revision: z.string().optional(),
    items: z.array(selfAccessReviewAnswerSchema),
  })
  .strict() satisfies z.ZodType<SelfAccessReviewResponse>;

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

export const parseSelfAccessReviewResponse = (
  value: unknown,
  expectedIds: Set<string>
): SelfAccessReviewResponse => {
  const parsed = selfAccessReviewResponseSchema.safeParse(value);
  if (!parsed.success) {
    throw new SelfAccessReviewContractError(
      `Malformed self-access review response: ${parsed.error.issues
        .map((issue) =>
          `${issue.path.length > 0 ? issue.path.join('.') : 'response'} ${issue.message}`.trim()
        )
        .join('; ')}`
    );
  }
  parsed.data.items.forEach(({ id }) => {
    if (!expectedIds.delete(id)) {
      throw new SelfAccessReviewContractError(
        `Unexpected or duplicate access review answer "${id}"`
      );
    }
  });
  return parsed.data;
};
