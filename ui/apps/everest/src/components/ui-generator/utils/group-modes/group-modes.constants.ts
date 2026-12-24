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

import { FormMode, GROUP_MODE_FLAG_TYPES } from '../../ui-generator.types';

export const FORM_MODES: string[] = Object.values(FormMode);

const flagsOfKind = (kind: 'boolean' | 'string'): string[] =>
  Object.entries(GROUP_MODE_FLAG_TYPES)
    .filter(([, flagKind]) => flagKind === kind)
    .map(([flag]) => flag);

// Boolean flags applyModeOverrides reads with a truthy check.
export const GROUP_MODE_BOOL_FLAGS = flagsOfKind('boolean');

// String flags applyModeOverrides copies onto the group for the active mode.
export const GROUP_MODE_STRING_FLAGS = flagsOfKind('string');

// Every flag a group's mode may name (union of the above).
export const GROUP_MODE_FLAGS = Object.keys(GROUP_MODE_FLAG_TYPES);
