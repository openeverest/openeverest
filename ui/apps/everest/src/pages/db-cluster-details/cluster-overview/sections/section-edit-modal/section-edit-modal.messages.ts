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

import {
  formatSize,
  formatSizes,
  type ProvisionedSize,
} from 'utils/provisioned-storage';
import type { PendingResize } from './section-edit-modal.types';

const listResizes = (resizes: PendingResize[]) =>
  resizes
    .map(({ componentName, size, requested }) => {
      const sizes = `${formatSize(size)}, ${formatSize(requested)} requested`;
      return resizes.length > 1 ? `${componentName} ${sizes}` : sizes;
    })
    .join('; ');

export const Messages = {
  onSuccess: 'Section updated successfully',
  submitMessage: 'Save',
  missingSizes: (sizes: ProvisionedSize[], canEnterAnother: boolean) =>
    `This instance has no disk size set. Saving also records its current size (${formatSizes(sizes)})${canEnterAnother ? ', unless you enter another one' : ''}.`,
  // TODO should be moved to ui-schema of provider with "tooltip" property or can be a part of hardcoded module of openeverest errors, needs discussions
  volumeExpansionUnsupported:
    "You can't change the disk size as the selected storage class doesn't support volume expansion.",
  pendingResizes: (resizes: PendingResize[], canExpand: boolean) =>
    `Current disk size: ${listResizes(resizes)}. ${
      canExpand
        ? 'If the expansion failed, enter the current size to cancel it.'
        : "The storage class doesn't support volume expansion, so enter the current size to cancel it."
    }`,
  onlyCurrentSize: (size: string) =>
    `The storage class doesn't support volume expansion. Enter the current size, ${formatSize(size)}.`,
};
