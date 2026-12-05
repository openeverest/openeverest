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

import { SHOW_MORE_LINK_SX } from '../show-more-dialog/show-more-dialog.constants';

// The count reads as the text of its row, with an arrow saying it opens more.
export const TOGGLE_LINK_SX = {
  ...SHOW_MORE_LINK_SX,
  display: 'inline-flex',
  alignItems: 'center',
  alignSelf: 'auto',
};
