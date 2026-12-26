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

// The authorization shapes a review answer and a structured 403 share. They
// read as tolerant readers: a field a newer server adds is dropped, so it never
// breaks a client built before it; a known field with a wrong value is an
// error.

type PermissionRequirement =
  HttpApi.components['schemas']['PermissionRequirement'];
type APIErrorCause = HttpApi.components['schemas']['APIErrorCause'];

export const permissionRequirementSchema = z.object({
  resource: z.string(),
  action: z.string(),
  cluster: z.string(),
  namespace: z.string().optional(),
  name: z.string().optional(),
}) satisfies z.ZodType<PermissionRequirement>;

export const apiErrorCauseSchema = z.object({
  reason: z.string().optional(),
  message: z.string().optional(),
  field: z.string().optional(),
  required: z.array(permissionRequirementSchema).optional(),
}) satisfies z.ZodType<APIErrorCause>;

export const forbiddenCauseSchema = apiErrorCauseSchema.extend({
  reason: z.string(),
}) satisfies z.ZodType<APIErrorCause & { reason: string }>;
