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

import type { TypographyProps } from '@mui/material';
import type { Provider } from 'shared-types/api.types';

export interface ProviderIdentityProps {
  label: string;
  description?: string;
  icon?: string;
  // When true, render the description helper (tooltip icon) if there is a
  // description. Used by the tiles grid; drawer rows leave this off.
  showDescription?: boolean;
  // When true, clamp the label to a single ellipsised line. Used by drawer rows.
  ellipsis?: boolean;
  labelVariant?: TypographyProps['variant'];
}

export interface ProviderDisplay {
  name: string;
  label: string;
  description?: string;
  // Inline PNG or WebP data URL from the Provider's spec.iconData.
  icon?: string;
}

export type ResolveProviderDisplayInput = Pick<Provider, 'metadata' | 'spec'>;
