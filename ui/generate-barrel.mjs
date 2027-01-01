#!/usr/bin/env node
// Scans ui/api/*.types.ts and ui/api/*.gen.ts and writes ui/api/index.ts,
// exporting each file under its own namespace to avoid symbol collisions
// across OpenAPI specs.
// Called automatically by generate-openapi-types / generate-openapi-type targets.

import { readdirSync, readFileSync, writeFileSync } from 'fs';
import { join, dirname } from 'path';
import { fileURLToPath } from 'url';

const uiDir = dirname(fileURLToPath(import.meta.url));
const apiUiDir = join(uiDir, 'api');
// Without a header of its own, index.ts gets one from hack/add_copyright.py
// with the current year, so it would change every January.
const licenseHeader = readFileSync(join(uiDir, '../hack/boilerplate.go.txt'), 'utf8').trim();

const files = readdirSync(apiUiDir)
  .filter((f) => f.endsWith('.types.ts') || f.endsWith('.gen.ts'))
  .sort();

if (files.length === 0) {
  console.error('No *.types.ts or *.gen.ts files found in ui/api/. Run make generate-openapi-types first.');
  process.exit(1);
}

const toNamespace = (filename) =>
  // crds.gen.types.ts -> CrdsGen  |  http-api.types.ts -> HttpApi  |  authz.gen.ts -> AuthzGen
  filename
    .replace(/(\.types)?\.ts$/, '')
    .split(/[^a-zA-Z0-9]+/)
    .filter(Boolean)
    .map((p) => p.charAt(0).toUpperCase() + p.slice(1))
    .join('');

const lines = [
  licenseHeader,
  '',
  '// AUTO-GENERATED — do not edit manually.',
  '// Re-run `make generate-openapi-types` in ui/ to update.',
  '//',
  '// Each file is exported under its own namespace to avoid collisions:',
  ...files.map((f) => `//   ${toNamespace(f)} → ./${f.replace('.ts', '')}`),
  '',
  ...files.map((f) => `export * as ${toNamespace(f)} from './${f.replace('.ts', '')}';`),
  '',
];

writeFileSync(join(apiUiDir, 'index.ts'), lines.join('\n'));
console.log(`✔ ui/api/index.ts updated (${files.length} file(s)): ${files.map(toNamespace).join(', ')}`);
