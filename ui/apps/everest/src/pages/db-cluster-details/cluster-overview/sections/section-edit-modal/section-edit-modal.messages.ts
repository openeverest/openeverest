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

import { formatQuantity } from 'components/ui-generator/utils/quantity';
import type { ProvisionedSize } from 'utils/provisioned-storage';

const listSizes = (sizes: ProvisionedSize[]) =>
  sizes
    .map(({ componentName, size }) => {
      const amount = formatQuantity(size, 'Gi') ?? size;
      return sizes.length > 1 ? `${componentName} ${amount}` : amount;
    })
    .join(', ');

export const Messages = {
  onSuccess: 'Section updated successfully',
  submitMessage: 'Save',
  missingSizes: (sizes: ProvisionedSize[]) =>
    `This instance has no disk size set. Saving also records its current size (${listSizes(sizes)}), unless you enter another one.`,
};
