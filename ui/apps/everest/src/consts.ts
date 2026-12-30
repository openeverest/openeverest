// everest
// Copyright (C) 2023 Percona LLC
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

export const FILE_NOT_INSTANCE_OF_FILE_ERROR = 'Not a valid file';
export const DATE_FORMAT = "dd'/'MM'/'yyyy 'at' HH':'mm";
export const PITR_DATE_FORMAT = "dd'/'MM'/'yyyy 'at' HH':'mm':'ss";

export const MAX_DB_CLUSTER_NAME_LENGTH = 22;
export const DEFAULT_CLUSTER_NAME = 'main';
// export const MAX_RFC_1123_NAME_LENGTH = 63;
export const MAX_SCHEDULE_NAME_LENGTH = 57;
export const EVEREST_JWT_ISSUER = 'openeverest';
export const PG_SLOTS_LIMIT = 3;

export enum DbWizardForm {
  dbName = 'dbName',
  provider = 'provider',
  k8sNamespace = 'k8sNamespace',
  topology = 'topology.type',
  presetId = 'presetId',
}

export const DbWizardFormFields = {
  ...DbWizardForm,
};
