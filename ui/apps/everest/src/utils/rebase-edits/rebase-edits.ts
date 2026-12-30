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
  deepClone,
  formatPath,
  isPlainObject,
} from 'components/ui-generator/utils/object-path';
import { isSameJsonDocument } from 'utils/json-document';

const applyEdits = (
  base: Record<string, unknown>,
  edited: Record<string, unknown>,
  target: Record<string, unknown>,
  parentPath: readonly string[] = []
): string[] => {
  const keys = new Set([...Object.keys(base), ...Object.keys(edited)]);
  return [...keys].flatMap((key) => {
    const was = base[key];
    const wanted = edited[key];
    const now = target[key];
    if (isSameJsonDocument(was, wanted) || isSameJsonDocument(now, wanted)) {
      return [];
    }
    const path = [...parentPath, key];
    if (isPlainObject(wanted) && isPlainObject(now)) {
      return applyEdits(isPlainObject(was) ? was : {}, wanted, now, path);
    }
    if (wanted === undefined) {
      delete target[key];
    } else {
      target[key] = wanted;
    }
    return isSameJsonDocument(was, now) ? [] : [formatPath(path)];
  });
};

interface RebaseEditsParams<T> {
  // What the edit started from.
  base: T;
  edited: T;
  latest: T;
}

// Puts only what changed between `base` and `edited` onto `latest`. A path that
// also changed in `latest`, to another value, is a conflict: the edit is still
// applied there, and the caller decides whether that is acceptable. A list is
// one value, so changes to two different entries of it conflict too: entries
// aren't matched up, not even by name where the CRD declares a list as a map.
export const rebaseEdits = <T extends Record<string, unknown>>({
  base,
  edited,
  latest,
}: RebaseEditsParams<T>): { rebased: T; conflicts: string[] } => {
  const rebased = deepClone(latest);
  const conflicts = applyEdits(base, edited, rebased);
  return { rebased, conflicts };
};
