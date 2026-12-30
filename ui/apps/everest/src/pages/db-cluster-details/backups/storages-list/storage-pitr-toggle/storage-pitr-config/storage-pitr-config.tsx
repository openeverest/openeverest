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

import { useState } from 'react';
import { InstanceConflictAlert } from 'components/instance-conflict-alert';
import { PitrConfigModal } from 'components/pitr-config-modal';
import { PitrParameters } from 'components/pitr-config-modal/pitr-config-modal.types';
import { useUpdateDbInstanceWithConflictRetry } from 'hooks/api/db-instances/useUpdateDbInstance';
import { BackupClass } from 'shared-types/backups.types';
import { Instance } from 'shared-types/api.types';
import { buildPitrPayload, withStoragePitr } from '../../../pitr.utils';

interface StoragePitrConfigProps {
  instance: Instance;
  storageName: string;
  backupClass: BackupClass | undefined;
  onClose: () => void;
}

const getStoragePitr = (instance: Instance, storageName: string) =>
  instance.spec?.backup?.storages?.find(
    (storage) => storage.storageRef.name === storageName
  )?.pitr;

export const StoragePitrConfig = ({
  instance: currentInstance,
  storageName,
  backupClass,
  onClose,
}: StoragePitrConfigProps) => {
  // The page keeps polling, while the form keeps the parameters it opened with.
  const [instance, setInstance] = useState(currentInstance);
  const {
    mutate: updateInstance,
    isPending,
    error,
    reset,
  } = useUpdateDbInstanceWithConflictRetry(instance, {
    onSuccess: onClose,
    suppressConflictNotifications: true,
  });

  const pitr = getStoragePitr(instance, storageName);

  const handleSubmit = (parameters: PitrParameters | undefined) =>
    updateInstance(
      withStoragePitr(
        instance,
        storageName,
        buildPitrPayload(pitr, { enabled: true, parameters })
      )
    );

  const handleLoadLatest = (latest: Instance) => {
    // Saving parameters would turn PITR back on.
    if (!getStoragePitr(latest, storageName)?.enabled) {
      onClose();
      return;
    }
    reset();
    setInstance(latest);
  };

  return (
    <PitrConfigModal
      key={instance.metadata?.resourceVersion}
      open
      storageName={storageName}
      backupClass={backupClass}
      currentParameters={pitr?.parameters}
      submitting={isPending}
      namespace={instance.metadata?.namespace}
      onClose={onClose}
      onSubmit={handleSubmit}
      alert={
        <InstanceConflictAlert error={error} onLoadLatest={handleLoadLatest} />
      }
    />
  );
};
