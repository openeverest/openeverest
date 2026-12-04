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

/**
 * Shared object-path utilities for navigating, mutating, and inspecting
 * nested objects by dot-separated paths (e.g. "spec.components.proxy.replicas").
 *
 * Keys that themselves contain dots (e.g. Kubernetes qualified names like
 * "nvidia.com/gpu") must use bracket-quoted segments:
 * "resources.limits['nvidia.com/gpu']".
 *
 * React Hook Form splits field names on `.` and `[`, so schema/API paths are
 * converted to RHF-safe form ids via {@link toFormId} at the form boundary and
 * converted back from registered paths during postprocessing.
 */

// `-` is safe in dot notation (and React Hook Form names), so it stays unquoted.
const SIMPLE_SEGMENT = /^[A-Za-z0-9_-]+$/;

/**
 * Splits a path into segments. Supports dot separators and bracket-quoted
 * segments (`['a.b']` / `["a.b"]`). Backslash escapes the quote and backslash
 * itself inside brackets. Unquoted bracket segments are unsupported.
 */
export const parsePath = (path: string): string[] => {
  if (typeof path !== 'string' || path.length === 0) {
    return [];
  }

  const parts: string[] = [];
  let i = 0;

  const invalidPath = (position: number, reason: string): never => {
    throw new Error(
      `Invalid path "${path}" at position ${position}: ${reason}.`
    );
  };

  while (i < path.length) {
    const char = path[i];

    if (char === '[') {
      const bracketPosition = i;
      i += 1;
      while (i < path.length && path[i] === ' ') i += 1;

      const quote = path[i];
      if (quote !== "'" && quote !== '"') {
        invalidPath(i, 'bracket segments must contain a quoted key');
      }

      i += 1;
      let segment = '';
      let closedQuote = false;
      while (i < path.length) {
        const current = path[i];
        if (current === '\\' && i + 1 < path.length) {
          const next = path[i + 1];
          if (next === quote || next === '\\') {
            segment += next;
            i += 2;
            continue;
          }
        }
        if (current === quote) {
          closedQuote = true;
          i += 1;
          break;
        }
        segment += current;
        i += 1;
      }

      if (!closedQuote) {
        invalidPath(bracketPosition, 'unclosed quoted bracket key');
      }
      if (segment.length === 0) {
        invalidPath(bracketPosition, 'bracket key cannot be empty');
      }

      while (i < path.length && path[i] === ' ') i += 1;
      if (path[i] !== ']') {
        invalidPath(i, "expected ']' after quoted bracket key");
      }
      parts.push(segment);
      i += 1;

      if (i < path.length && path[i] !== '.' && path[i] !== '[') {
        invalidPath(i, 'unexpected character after bracket expression');
      }
      if (path[i] === '.') {
        i += 1;
        if (i === path.length || path[i] === '.') {
          invalidPath(i, 'expected a path segment after separator');
        }
      }
      continue;
    }

    if (char === '.') {
      invalidPath(i, 'empty path segment');
    }
    if (char === ']') {
      invalidPath(i, "unexpected ']' outside a bracket expression");
    }

    const segmentStart = i;
    while (i < path.length && path[i] !== '.' && path[i] !== '[') {
      if (path[i] === ']') {
        invalidPath(i, "unexpected ']' outside a bracket expression");
      }
      i += 1;
    }
    parts.push(path.slice(segmentStart, i));

    if (path[i] === '.') {
      i += 1;
      if (i === path.length || path[i] === '.') {
        invalidPath(i, 'expected a path segment after separator');
      }
    }
  }

  return parts;
};

/**
 * Canonical API path from segments. Segments with dots, slashes, spaces, or
 * other special chars become bracket-quoted (`['a.b']`).
 */
export const formatPath = (parts: string[]): string => {
  let out = '';
  for (const part of parts) {
    if (part.length === 0) continue;
    if (SIMPLE_SEGMENT.test(part)) {
      out += out.length > 0 ? `.${part}` : part;
    } else {
      const escaped = part.replace(/\\/g, '\\\\').replace(/'/g, "\\'");
      // Bracket segments never take a leading dot:
      // "resources.limits['nvidia.com/gpu']"
      out += `['${escaped}']`;
    }
  }
  return out;
};

// Plain form-field name prefixing (React Hook Form names), not canonical paths.
export const appendPath = (base: string | undefined, path: string): string =>
  base ? `${base}.${path}` : path;

// React Hook Form splits field names on `.` and `[`, so a form id can never
// carry the canonical bracket syntax. `~` is kept for toggleable switch names.
const FORM_SEGMENT = /^[A-Za-z0-9_~-]+$/;

const encodeFormSegment = (part: string): string =>
  encodeURIComponent(part).replace(/\./g, '%2E');

/**
 * Maps an API path to a React Hook Form safe field id (its inverse is
 * {@link toApiPath}). Unsafe segments are percent-encoded, so the id only ever
 * contains dots as segment separators:
 * "resources.limits['nvidia.com/gpu']" → "resources.limits.nvidia%2Ecom%2Fgpu".
 */
export const toFormId = (path: string): string =>
  parsePath(path)
    .map((part) => (FORM_SEGMENT.test(part) ? part : encodeFormSegment(part)))
    .join('.');

// Inverse of {@link toFormId}: form id → canonical API path.
export const toApiPath = (formId: string): string =>
  formatPath(
    formId.split('.').map((part) => {
      try {
        return decodeURIComponent(part);
      } catch {
        return part;
      }
    })
  );

/**
 * Returns canonical string prefixes for a path, including the full path.
 */
export const getPathPrefixes = (path: string): string[] => {
  const parts = parsePath(path);
  const prefixes: string[] = [];
  for (let i = 1; i <= parts.length; i++) {
    prefixes.push(formatPath(parts.slice(0, i)));
  }
  return prefixes;
};

export const isPlainObject = (
  value: unknown
): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

// Empty value contract (applies to all field types by default):
// - Removed: undefined, null, ''
// - Preserved: false, 0, [], non-empty objects
export const isEmptyFieldValue = (value: unknown): boolean =>
  value === undefined || value === null || value === '';

export const isSameOrNestedPath = (a: string, b: string): boolean => {
  const aParts = parsePath(a);
  const bParts = parsePath(b);
  const shorter = aParts.length <= bParts.length ? aParts : bParts;
  const longer = aParts.length <= bParts.length ? bParts : aParts;
  return shorter.every((part, index) => longer[index] === part);
};

export const deepClone = <T>(value: T): T => {
  if (typeof structuredClone === 'function') {
    return structuredClone(value);
  }
  return JSON.parse(JSON.stringify(value)) as T;
};

export const resolvePath = (
  path: string | string[] | undefined
): string | undefined => {
  if (typeof path === 'string') {
    return path || undefined;
  }

  if (Array.isArray(path)) {
    return path.find((p): p is string => typeof p === 'string' && !!p);
  }

  return undefined;
};

export const getByPath = (
  obj: Record<string, unknown>,
  path: string
): unknown => {
  if (typeof path !== 'string' || path.length === 0) {
    return undefined;
  }

  return parsePath(path).reduce<unknown>((current, key) => {
    if (!isPlainObject(current)) {
      return undefined;
    }

    return current[key];
  }, obj);
};

export const setByPath = (
  obj: Record<string, unknown>,
  path: string,
  value: unknown
): void => {
  if (typeof path !== 'string' || path.length === 0) {
    return;
  }

  const parts = parsePath(path);
  if (parts.length === 0) return;
  let current: Record<string, unknown> = obj;

  for (let i = 0; i < parts.length - 1; i++) {
    const key = parts[i];
    if (!isPlainObject(current[key])) {
      current[key] = {};
    }
    current = current[key] as Record<string, unknown>;
  }

  current[parts[parts.length - 1]] = value;
};

export const deleteByPath = (
  obj: Record<string, unknown>,
  path: string
): void => {
  if (typeof path !== 'string' || path.length === 0) {
    return;
  }

  const parts = parsePath(path);
  if (parts.length === 0) return;
  let current: Record<string, unknown> = obj;

  for (let i = 0; i < parts.length - 1; i++) {
    const key = parts[i];
    const next = current[key];
    if (!isPlainObject(next)) {
      return;
    }
    current = next;
  }

  delete current[parts[parts.length - 1]];
};

export type FlatEntry = { key: string; value: unknown };

// Also removes ancestors left empty, so a cleared section doesn't linger as `{}`.
export const deleteByPathAndEmptyParents = (
  obj: Record<string, unknown>,
  path: string
): void => {
  const parts = parsePath(path);
  if (parts.length === 0) return;

  deleteByPath(obj, path);

  for (let depth = parts.length - 1; depth > 0; depth--) {
    const parentParts = parts.slice(0, depth);
    let parent: unknown = obj;
    for (const key of parentParts) {
      if (!isPlainObject(parent)) return;
      parent = parent[key];
    }
    if (!isPlainObject(parent) || Object.keys(parent).length > 0) return;

    // Delete the empty parent by walking segments (works for both API paths
    // and form ids without re-stringifying into the wrong dialect).
    let current: Record<string, unknown> = obj;
    for (let i = 0; i < parentParts.length - 1; i++) {
      const next = current[parentParts[i]];
      if (!isPlainObject(next)) return;
      current = next;
    }
    delete current[parentParts[parentParts.length - 1]];
  }
};

// Like deleteByPathAndEmptyParents, but the first segment (e.g. `spec`) stays,
// empty or not: CEL fails on an unknown variable, not on an absent field.
export const deleteByPathBelowRoot = (
  obj: Record<string, unknown>,
  path: string
): void => {
  const [root, ...rest] = path.split('.');
  const scope = obj[root];
  if (isPlainObject(scope) && rest.length > 0) {
    deleteByPathAndEmptyParents(scope, rest.join('.'));
  }
};

export const flattenObject = (obj: unknown, prefix = ''): FlatEntry[] => {
  const result: FlatEntry[] = [];
  if (!isPlainObject(obj)) return result;

  const prefixParts = prefix ? parsePath(prefix) : [];
  for (const [k, v] of Object.entries(obj)) {
    const fullKey = formatPath([...prefixParts, k]);
    if (isPlainObject(v)) {
      result.push(...flattenObject(v, fullKey));
    } else {
      result.push({ key: fullKey, value: v });
    }
  }

  return result;
};

export const deepMerge = (
  base: Record<string, unknown>,
  updates: Record<string, unknown>
): Record<string, unknown> => {
  const result: Record<string, unknown> = { ...base };
  for (const key of Object.keys(updates)) {
    const baseVal = result[key];
    const updateVal = updates[key];
    if (isPlainObject(baseVal) && isPlainObject(updateVal)) {
      result[key] = deepMerge(baseVal, updateVal);
    } else {
      result[key] = updateVal;
    }
  }
  return result;
};

export const formatDisplayValue = (value: unknown): string => {
  if (value === undefined || value === null) return '\u2014';
  if (typeof value === 'boolean') return value ? 'Yes' : 'No';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
};
