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

import { DbWizardFormFields } from 'consts';
import { renderAuthorizationError } from 'utils/authorization-errors/authorization-errors';
import { BACKUP_SCHEDULES_FIELD } from './database-form-body/steps/backup-step';
import { MONITORING_DESTINATIONS_FIELD } from 'components/monitoring-destinations-picker';

export const buildDatabaseFormAuthorizationError = (
  error: unknown,
  fieldPaths: string[]
) =>
  renderAuthorizationError(error, fieldPaths, {
    'metadata.name': DbWizardFormFields.dbName,
    'metadata.namespace': DbWizardFormFields.k8sNamespace,
    'spec.providerRef.name': DbWizardFormFields.provider,
    'spec.topology.type': DbWizardFormFields.topology,
    'spec.backup.storages': BACKUP_SCHEDULES_FIELD,
    'spec.monitoring.destinations': MONITORING_DESTINATIONS_FIELD,
  });
