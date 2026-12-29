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

import { useMemo } from 'react';
import { getDBWizardSchema } from '../database-form-schema.js';
import { DbInstanceName } from '../database-form.types.js';
import { ZodTypeAny } from 'zod';

export const useDbValidationSchema = (
  dbInstances: DbInstanceName[],
  openApiValidationSchema?: ZodTypeAny,
  stepsValidationSchema?: ZodTypeAny,
  topologies?: string[]
) => {
  const schema = useMemo(() => {
    return getDBWizardSchema(
      dbInstances,
      openApiValidationSchema,
      stepsValidationSchema,
      topologies
    );
  }, [dbInstances, openApiValidationSchema, stepsValidationSchema, topologies]);

  return schema;
};
