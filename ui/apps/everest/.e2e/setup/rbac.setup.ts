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

import { execSync } from 'child_process';
import { OPENEVEREST_NAMESPACE } from '@e2e/constants';
import { switchUser } from '@e2e/utils/user';
import { test as setup } from '@playwright/test';

setup('RBAC setup', async ({ page }) => {
  execSync(
    `kubectl patch configmap/openeverest-rbac --namespace ${OPENEVEREST_NAMESPACE} --type merge -p '{"data":{"enabled": "true", "policy.csv":"g,${process.env.RBAC_USER},role:admin"}}'`
  );
  await switchUser(page, process.env.RBAC_USER, process.env.RBAC_PASSWORD);
});
