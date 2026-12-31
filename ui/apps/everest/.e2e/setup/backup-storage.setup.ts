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

import { expect, test as setup } from '@playwright/test';
import 'dotenv/config';
import { getCITokenFromLocalStorage } from '../utils/localStorage';
import { createBackupStorage, S3BackupStorage } from '../utils/backup-storage';
import { EVEREST_CI_NAMESPACES, getBucketNamespacesMap } from '../constants';

const {
  OPENEVEREST_LOCATION_ACCESS_KEY,
  OPENEVEREST_LOCATION_SECRET_KEY,
  OPENEVEREST_LOCATION_REGION,
  OPENEVEREST_LOCATION_URL,
  OPENEVEREST_S3_ACCESS_KEY,
  OPENEVEREST_S3_SECRET_KEY,
  OPENEVEREST_S3_REGION,
  OPENEVEREST_S3_URL,
} = process.env;

setup.describe.serial('Backup Storage setup', () => {
  setup('Create Backup Storages', async ({ request }) => {
    const token = await getCITokenFromLocalStorage();
    const promises: Promise<unknown>[] = [];
    // This has a nested array structure, in the form of
    // [
    //   ['bucket1', 'namespace1'],
    //   ['bucket2', 'namespace2'],
    // ]
    const bucketNamespacesMap = getBucketNamespacesMap();

    bucketNamespacesMap.forEach(async ([bucket, namespace]) => {
      const isEverestTesting = bucket === 'everest-testing';
      const storage: S3BackupStorage = isEverestTesting
        ? {
            name: bucket,
            bucket,
            endpointURL: OPENEVEREST_S3_URL,
            region: OPENEVEREST_S3_REGION,
            accessKeyId: OPENEVEREST_S3_ACCESS_KEY,
            secretAccessKey: OPENEVEREST_S3_SECRET_KEY,
            verifyTLS: true,
            forcePathStyle: false,
          }
        : {
            name: bucket,
            bucket,
            endpointURL: OPENEVEREST_LOCATION_URL,
            region: OPENEVEREST_LOCATION_REGION,
            implementation: 'other',
            accessKeyId: OPENEVEREST_LOCATION_ACCESS_KEY,
            secretAccessKey: OPENEVEREST_LOCATION_SECRET_KEY,
            verifyTLS: false,
            forcePathStyle: true,
          };

      promises.push(
        (async () => {
          let response = await createBackupStorage(
            request,
            namespace,
            storage,
            token
          );

          if (response.status() === 404) {
            const body = await response.json();
            const isMissingNamespace =
              body?.message && body.message.includes('not found');

            if (isMissingNamespace) {
              response = await createBackupStorage(
                request,
                EVEREST_CI_NAMESPACES.EVEREST_UI,
                storage,
                token
              );
            }
          }

          expect([200, 201, 409]).toContain(response.status());
        })()
      );
    });
    await Promise.all(promises);
  });
});
