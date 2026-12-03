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

import { z } from 'zod';
import { Messages } from './register-cluster-dialog.messages';

export const registerClusterSchema = z.object({
  name: z
    .string()
    .min(1)
    .regex(/^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/, Messages.nameInvalid),
  server: z
    .string()
    .url(Messages.serverInvalid)
    .startsWith('https://', Messages.serverInvalid),
  bearerToken: z.string().min(1),
  caData: z.string().optional(),
});

export type RegisterClusterFormValues = z.infer<typeof registerClusterSchema>;
