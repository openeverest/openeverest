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

import { SvgIconProps } from '@mui/material';
import {
  ErrorIcon,
  PausedIcon,
  PendingIcon,
  SuccessIcon,
  UnknownIcon,
  WarningIcon,
} from '@openeverest/ui-lib';
import { BaseStatus } from './status-field.types';

export const STATUS_TO_ICON: Record<
  BaseStatus,
  (props: SvgIconProps) => React.JSX.Element
> = {
  success: SuccessIcon,
  warning: WarningIcon,
  error: ErrorIcon,
  pending: PendingIcon,
  paused: PausedIcon,
  unknown: UnknownIcon,
  deleting: PendingIcon,
  creating: PendingIcon,
  upgrading: PendingIcon,
  importing: PendingIcon,
};
