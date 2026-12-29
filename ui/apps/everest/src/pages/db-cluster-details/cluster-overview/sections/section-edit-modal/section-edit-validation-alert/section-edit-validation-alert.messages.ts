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

import type { RemainingSetting } from './section-edit-validation-alert.types';

export const Messages = {
  title: 'The section could not be updated',
  fallback: 'The API rejected this change. Review the values and try again.',
  toggleTitle: (toggle: string) => `Couldn't switch off ${toggle}`,
  toggleDescription: (component: string) =>
    `The switch only removes the fields inside it. The "${component}" component still has other settings:`,
  remainingSetting: ({ path, field }: RemainingSetting) =>
    field
      ? `${field.label} (${field.section})`
      : `${path} (only in the instance YAML)`,
  toggleHint: (component: string) =>
    `If you can't clear them in the form, delete the whole "${component}" component in the instance YAML.`,
  apiMessage: (message: string) => `API response: ${message}`,
};
