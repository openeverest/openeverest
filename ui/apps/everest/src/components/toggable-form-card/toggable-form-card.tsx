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

import { SwitchProps, Tooltip } from '@mui/material';
import { SwitchInput } from '@openeverest/ui-lib';
import { FormCard } from 'components/form-card';

const ToggableFormCard = ({
  title,
  description,
  bottomSlot,
  switchInputName,
  tooltipText,
  switchFieldProps,
}: {
  title: string;
  description: string;
  bottomSlot: React.ReactNode;
  switchInputName: string;
  tooltipText?: string;
  switchFieldProps?: SwitchProps;
}) => {
  return (
    <FormCard
      title={title}
      description={description}
      cardContent={bottomSlot}
      controlComponent={
        <Tooltip title={tooltipText} placement="top" arrow>
          <span>
            <SwitchInput
              label="Enable"
              name={switchInputName}
              switchFieldProps={switchFieldProps}
            />
          </span>
        </Tooltip>
      }
    />
  );
};

export default ToggableFormCard;
