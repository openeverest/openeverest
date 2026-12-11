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

export interface KeyValueEntry {
  /** Left out by an entry of a list, which is a value alone. */
  key?: string;
  value: string | number;
  /** The row shows a mask in place of the entry, so the summary offers no copy. */
  masked?: boolean;
}

export interface KeyValueSummaryProps {
  entries: KeyValueEntry[];
  /** The dialog's title: the name of the field the entries belong to. */
  label: string;
  dataTestId?: string;
}
