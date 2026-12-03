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

import { TextInput } from '@percona/ui-lib';
import { FormDialog } from 'components/form-dialog';
import { useRegisterCluster } from 'hooks/api/clusters/useClusterMutations';
import { Messages } from './register-cluster-dialog.messages';
import {
  RegisterClusterFormValues,
  registerClusterSchema,
} from './register-cluster-dialog.schema';

interface RegisterClusterDialogProps {
  onClose: () => void;
}

export const RegisterClusterDialog = ({
  onClose,
}: RegisterClusterDialogProps) => {
  const { mutate, isPending } = useRegisterCluster();

  const handleSubmit = ({
    name,
    server,
    bearerToken,
    caData,
  }: RegisterClusterFormValues) =>
    mutate(
      {
        name,
        server,
        bearerToken,
        // The API takes the PEM base64-encoded.
        caData: caData?.trim() ? btoa(caData.trim()) : undefined,
      },
      { onSuccess: onClose }
    );

  return (
    <FormDialog<RegisterClusterFormValues>
      isOpen
      closeModal={onClose}
      headerMessage={Messages.header}
      submitMessage={Messages.submit}
      schema={registerClusterSchema}
      defaultValues={{ name: '', server: '', bearerToken: '', caData: '' }}
      onSubmit={handleSubmit}
      submitting={isPending}
      dataTestId="register-cluster"
    >
      <TextInput name="name" label={Messages.name} isRequired />
      <TextInput name="server" label={Messages.server} isRequired />
      <TextInput
        name="bearerToken"
        label={Messages.bearerToken}
        isRequired
        textFieldProps={{ type: 'password' }}
      />
      <TextInput
        name="caData"
        label={Messages.caData}
        textFieldProps={{
          multiline: true,
          minRows: 3,
          helperText: Messages.caDataHelper,
        }}
      />
    </FormDialog>
  );
};
