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

import { DbEngineType } from '@openeverest/types';
import { ConfirmDialog } from 'components/confirm-dialog/confirm-dialog';
import PodSchedulingPoliciesTable from 'components/pod-scheduling-policies-table';
import { PodSchedulingPolicy } from 'shared-types/affinity.types';
import { dbPayloadToAffinityRules } from 'utils/db';

type Props = {
  engineType: DbEngineType;
  policy: PodSchedulingPolicy;
  handleClose: () => void;
};
const PoliciesDialog = ({ engineType, policy, handleClose }: Props) => {
  return (
    <ConfirmDialog
      open
      cancelMessage={undefined}
      selectedId="pod-scheduling-policies"
      headerMessage={policy.metadata.name}
      closeModal={handleClose}
      handleConfirm={handleClose}
      submitMessage="OK"
      maxWidth="xl"
    >
      <PodSchedulingPoliciesTable
        viewOnly
        rules={dbPayloadToAffinityRules(policy)}
        engineType={engineType}
      />
    </ConfirmDialog>
  );
};

export default PoliciesDialog;
