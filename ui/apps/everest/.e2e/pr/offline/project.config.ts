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

import { PlaywrightTestProject } from '@playwright/test';

// Not a dependency of 'pr': CI runs it on its own, after uninstalling
// plugin-hub and blocking the cluster's outbound traffic (dev-fe-e2e.yaml).
export const offlineProject: PlaywrightTestProject[] = [
  {
    name: 'pr:offline',
    testDir: './pr/offline',
    testMatch: /no-plugin-hub\.e2e\.ts/,
  },
];
