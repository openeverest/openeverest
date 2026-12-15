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
import { SelfAccessReviewContractError } from './self-access-reviews.errors';

type PermissionRequirement =
  HttpApi.components['schemas']['PermissionRequirement'];
type APIErrorCause = HttpApi.components['schemas']['APIErrorCause'];
type SelfAccessReviewCondition =
  HttpApi.components['schemas']['SelfAccessReviewCondition'];
type SelfAccessReviewError =
  HttpApi.components['schemas']['SelfAccessReviewError'];
type SelfAccessReviewCreate =
  HttpApi.components['schemas']['SelfAccessReviewCreate'];

const permissionRequirementSchema = z.object({
  resource: z.string(),
  action: z.string(),
  cluster: z.string(),
  namespace: z.string().optional(),
  name: z.string().optional(),
}) satisfies z.ZodType<PermissionRequirement>;

const apiErrorCauseSchema = z.object({
  reason: z.string().optional(),
  message: z.string().optional(),
  field: z.string().optional(),
  required: z.array(permissionRequirementSchema).optional(),
}) satisfies z.ZodType<APIErrorCause>;

const selfAccessReviewConditionSchema = apiErrorCauseSchema.extend({
  scope: z.enum(['some', 'none']).optional(),
}) satisfies z.ZodType<SelfAccessReviewCondition>;

const selfAccessReviewErrorSchema = z.object({
  reason: z.string(),
  message: z.string(),
  field: z.string().optional(),
}) satisfies z.ZodType<SelfAccessReviewError>;

const selfAccessReviewCreateSchema = z
  .object({
    mode: z.enum(['full', 'presetOnly', 'none']),
    names: z.enum(['any', 'restricted']).optional(),
    patterns: z.array(z.string().min(1)).optional(),
  })
  .superRefine((create, context) => {
    if (create.mode === 'none') {
      if (create.names !== undefined || create.patterns !== undefined) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Create mode "none" must not contain name rules',
        });
      }
      return;
    }
    if (create.names === undefined) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Create metadata must contain name availability',
      });
    }
    if (create.names === 'any' && create.patterns !== undefined) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Create metadata with any name must not contain patterns',
      });
    }
    if (
      create.names === 'restricted' &&
      (!create.patterns?.length || create.patterns.some((pattern) => !pattern))
    ) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Restricted create metadata must contain name patterns',
      });
    }
  }) satisfies z.ZodType<SelfAccessReviewCreate>;

const selfAccessReviewAnswerSchema = z
  .object({
    id: z.string(),
    decision: z.enum(['allowed', 'denied', 'conditional', 'error']).optional(),
    scope: z.enum(['all', 'some', 'none']).optional(),
    reasons: z.array(apiErrorCauseSchema).optional(),
    conditions: z.array(selfAccessReviewConditionSchema).optional(),
    create: selfAccessReviewCreateSchema.optional(),
    error: selfAccessReviewErrorSchema.optional(),
  })
  .superRefine((answer, context) => {
    const hasDecision = answer.decision !== undefined;
    const hasScope = answer.scope !== undefined;
    if (hasDecision === hasScope) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Answer must contain exactly one of decision or scope',
      });
    }
    if (
      answer.decision === 'allowed' &&
      (answer.reasons || answer.conditions || answer.create || answer.error)
    ) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Allowed answer must not contain decision details',
      });
    }
    if (answer.decision === 'denied') {
      if (!answer.reasons?.length) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Denied answer must contain reasons',
        });
      }
      if (answer.conditions || answer.create || answer.error) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Denied answer must not contain unrelated details',
        });
      }
    }
    if (answer.decision === 'conditional') {
      if (!answer.conditions?.length) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Conditional answer must contain conditions',
        });
      }
      if (answer.reasons || answer.create || answer.error) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Conditional answer must not contain unrelated details',
        });
      }
    }
    if (answer.decision === 'error') {
      if (!answer.error) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Error answer must contain an error',
        });
      }
      if (answer.reasons || answer.conditions || answer.create) {
        context.addIssue({
          code: z.ZodIssueCode.custom,
          message: 'Error answer must not contain unrelated details',
        });
      }
    }
    if (answer.scope !== undefined && (answer.reasons || answer.error)) {
      context.addIssue({
        code: z.ZodIssueCode.custom,
        message: 'Scope answer must not contain decision details',
      });
    }
  }) satisfies z.ZodType<SelfAccessReviewAnswer>;

const selfAccessReviewResponseSchema = z.object({
  revision: z.string().optional(),
  items: z.array(selfAccessReviewAnswerSchema),
}) satisfies z.ZodType<SelfAccessReviewResponse>;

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
