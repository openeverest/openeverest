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

export interface RemainingSetting {
  path: string;
  // Where the form shows the setting. A setting without it is only in YAML.
  field?: { label: string; section: string };
}

export interface BlockedToggle {
  label: string;
  component: string;
  remaining: RemainingSetting[];
}

export interface SectionEditValidationIssue {
  message?: string;
  blockedToggles: BlockedToggle[];
}

export interface SectionEditValidationAlertProps {
  issue: SectionEditValidationIssue | undefined;
  onFormChange: () => void;
}
