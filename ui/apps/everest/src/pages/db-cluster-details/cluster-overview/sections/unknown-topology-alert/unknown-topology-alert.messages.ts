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
  title: "Some settings can't be edited here",
  body: (topologies: string[]) =>
    `This instance doesn't say which topology it uses, and its provider has several: ${topologies.join(', ')}. The settings below may be incomplete.`,
  hint: 'To edit them, set spec.topology.type in the Instance to the topology it runs.',
};
