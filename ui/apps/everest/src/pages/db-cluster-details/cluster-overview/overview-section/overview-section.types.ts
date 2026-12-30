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

import { LoadableChildrenProps } from '@openeverest/ui-lib';
import { ButtonProps } from '@mui/material';
import { ReactNode } from 'react';

export type OverviewSectionProps = {
  title?: string | ReactNode;
  editText?: string;
  dataTestId?: string;
  actionButtonProps?: ButtonProps & {
    'data-testid'?: string;
  };
  editable?: boolean;
  showTooltip?: boolean;
  disabledEditTooltipText?: string;
  // Adds an expand / collapse chevron to the heading.
  collapsible?: boolean;
  defaultExpanded?: boolean;
} & LoadableChildrenProps;
