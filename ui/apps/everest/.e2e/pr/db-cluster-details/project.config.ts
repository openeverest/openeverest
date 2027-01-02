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

import { CI_USER_STORAGE_STATE_FILE } from '@e2e/constants';
import { PlaywrightTestProject } from '@playwright/test';

export const dbClusterDetailsProject: PlaywrightTestProject[] = [
  {
    name: 'pr:db-cluster-details',
    testMatch: /.^/,
    dependencies: [
      'pr:db-cluster-details:edit-db-cluster',
      'pr:db-cluster:db-wizard',
    ],
  },
  {
    name: 'pr:db-cluster-details:edit-db-cluster',
    testMatch: /.^/,
    dependencies: [
      'pr:db-cluster-details:edit-db-cluster:db-version-upgrade',
      // 'pr:db-cluster-details:edit-db-cluster:',
      // 'pr:db-cluster-details:edit-db-cluster:',
    ],
  },
  {
    name: 'pr:db-cluster-details:edit-db-cluster:db-version-upgrade',
    testDir: './pr/db-cluster-details/edit-db-cluster',
    testMatch: /db-version-upgrade\.e2e\.ts/,
    dependencies: ['global:auth:ci:setup'],
    use: {
      storageState: CI_USER_STORAGE_STATE_FILE,
    },
  },
];
