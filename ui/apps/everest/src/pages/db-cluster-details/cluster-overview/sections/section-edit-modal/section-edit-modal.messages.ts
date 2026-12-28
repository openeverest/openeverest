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

export const Messages = {
  onSuccess: 'Section updated successfully',
  submitMessage: 'Save',
  validationErrorTitle: 'The section could not be updated',
  validationErrorFallback:
    'The API rejected this change. Review the values and try again.',
  toggleBlockedTitle: (label: string) => `Couldn't switch off ${label}`,
  toggleBlockedDescription:
    'The toggle only changes the fields inside it. Remove these remaining values first:',
  valueInCurrentSection: (label: string) =>
    `${label} - clear it in this section.`,
  valueInSection: (label: string, section: string) =>
    `${label} - edit it in ${section}.`,
  valueInYaml: (label: string, path: string) =>
    `${label} - remove ${path} from the instance YAML.`,
};
