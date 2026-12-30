#!/usr/bin/env node
// The npm packages this workspace publishes for plugin authors, such as
// @openeverest/plugin-sdk and @openeverest/plugin-theme: every package under
// packages/ whose package.json isn't private. Each keeps its own version,
// which a pull request bumps; the Publish npm packages workflow
// (.github/workflows/publish-npm.yml) publishes it when a maintainer runs it
// (see RELEASE.md). CI packs them and runs the publish as a dry run.
//
//   node npm-packages.mjs list                     their names, dependencies first
//   node npm-packages.mjs check                    fail if a final version is older than npm's latest
//   node npm-packages.mjs pack <dir> [name...]     install, build and pack them (or the named ones) into <dir>
//   node npm-packages.mjs publish <dir> [--dry-run]
//                                                  publish what pack wrote to <dir>
//
// publish skips a version npm has already, so a re-run publishes only what
// is missing. A pre-release goes to the dist-tag "next" ("dev" for a dev
// build), so "latest" stays on the newest final release. A release of an
// older line than the tag holds goes to "release-X.Y" (for latest),
// "next-X.Y" or "dev-X.Y" and leaves the tag alone (pickDistTag; tests in
// npm-packages.test.mjs).

import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, readdirSync, realpathSync, writeFileSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = dirname(fileURLToPath(import.meta.url));
const repository = 'https://github.com/openeverest/openeverest';
const manifestFile = 'packages.json';
const semver =
  /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?$/;

function fail(message) {
  console.error(`::error::${message}`);
  process.exit(1);
}

function run(cmd, args, opts = {}) {
  const res = spawnSync(cmd, args, { stdio: 'inherit', ...opts });
  if (res.error) fail(`${cmd} ${args.join(' ')}: ${res.error.message}`);
  if (res.status !== 0) fail(`${cmd} ${args.join(' ')} exited with ${res.status}`);
}

// The workspace packages, by name.
function workspace() {
  const pkgs = new Map();
  const base = join(root, 'packages');
  for (const entry of readdirSync(base, { withFileTypes: true })) {
    const file = join(base, entry.name, 'package.json');
    if (!entry.isDirectory() || !existsSync(file)) continue;
    const json = JSON.parse(readFileSync(file, 'utf8'));
    pkgs.set(json.name, { dir: join(base, entry.name), file, json });
  }
  return pkgs;
}

const depKinds = ['dependencies', 'peerDependencies', 'optionalDependencies', 'devDependencies'];

// The published packages, dependencies first. Fails on a package that
// couldn't be installed or attested once published.
function published() {
  const pkgs = workspace();
  const pub = [...pkgs.values()].filter((p) => !p.json.private);
  const problems = [];
  for (const p of pub) {
    const { name, version, repository: repo, publishConfig } = p.json;
    const dir = relative(join(root, '..'), p.dir);
    if (!semver.test(version ?? '')) {
      problems.push(`${name}: version "${version}" is not a SemVer 2.0.0 version`);
    }
    // npm checks the provenance against repository.url.
    if (repo?.url !== `git+${repository}.git` || repo?.directory !== dir) {
      problems.push(`${name}: repository must be {"type": "git", "url": "git+${repository}.git", "directory": "${dir}"}`);
    }
    if (publishConfig?.access !== 'public') {
      problems.push(`${name}: publishConfig.access must be "public"`);
    }
    // Only devDependencies may name a private package: it is never published.
    for (const kind of depKinds.filter((k) => k !== 'devDependencies')) {
      for (const dep of Object.keys(p.json[kind] ?? {})) {
        if (pkgs.get(dep)?.json.private) {
          problems.push(`${name}: ${kind} names ${dep}, which is private and never published; bundle it or make it a devDependency`);
        }
      }
    }
  }
  if (problems.length) fail(`ui/npm-packages.mjs:\n${problems.join('\n')}`);

  const order = [];
  const state = new Map();
  const visit = (p, path) => {
    if (state.get(p.json.name) === 'done') return;
    if (state.get(p.json.name) === 'visiting') fail(`dependency cycle: ${[...path, p.json.name].join(' -> ')}`);
    state.set(p.json.name, 'visiting');
    for (const kind of depKinds) {
      for (const dep of Object.keys(p.json[kind] ?? {}).sort()) {
        const d = pkgs.get(dep);
        if (d && !d.json.private) visit(d, [...path, p.json.name]);
      }
    }
    state.set(p.json.name, 'done');
    order.push(p);
  };
  for (const p of pub.sort((a, b) => a.json.name.localeCompare(b.json.name))) visit(p, []);
  return order;
}

// The published packages named, all of them when none is, in dependency order.
function selected(names) {
  const order = published();
  if (!names.length) return order;
  const known = new Set(order.map((p) => p.json.name));
  const unknown = names.filter((n) => !known.has(n));
  if (unknown.length) fail(`not a published package: ${unknown.join(', ')}; they are ${[...known].join(', ')}`);
  return order.filter((p) => names.includes(p.json.name));
}

function pack(out, names) {
  const order = selected(names);
  mkdirSync(out, { recursive: true });
  // Installs and builds only these packages and the workspace packages they
  // depend on, each after its dependencies.
  const filters = order.flatMap((p) => ['--filter', `${p.json.name}...`]);
  run('pnpm', ['install', '--frozen-lockfile', ...filters], { cwd: root });
  run('pnpm', [...filters, 'run', 'build'], { cwd: root });
  const manifest = [];
  for (const p of order) {
    const { name, version } = p.json;
    // pnpm pack replaces workspace: ranges with versions; npm pack doesn't.
    run('pnpm', ['pack', '--pack-destination', out], { cwd: p.dir });
    const file = `${name.replace(/^@/, '').replace('/', '-')}-${version}.tgz`;
    if (!existsSync(join(out, file))) fail(`pnpm pack wrote no ${file} in ${out}`);
    manifest.push({ name, version, file });
  }
  writeFileSync(join(out, manifestFile), `${JSON.stringify(manifest, null, 2)}\n`);
  console.log(manifest.map((m) => `${m.name}@${m.version}: ${m.file}`).join('\n'));
}

// npm view, as JSON; undefined when npm has no such package or version.
// Other failures, such as a registry hiccup, are retried, then fail.
function npmView(spec, field) {
  let res;
  for (let attempt = 1; attempt <= 3; attempt++) {
    res = spawnSync('npm', ['view', spec, field, '--json'], { encoding: 'utf8' });
    if (res.error) fail(`npm view ${spec}: ${res.error.message}`);
    if (res.status === 0) return res.stdout.trim() ? JSON.parse(res.stdout) : undefined;
    if (/E404/.test(res.stdout + res.stderr)) return undefined;
    if (attempt < 3) spawnSync('sleep', [String(5 * attempt)]);
  }
  fail(`npm view ${spec} ${field} exited with ${res.status}:\n${res.stderr}`);
}

function compareFinal(a, b) {
  const pa = a.split('.').map(Number);
  const pb = b.split('.').map(Number);
  for (let i = 0; i < 3; i++) if (pa[i] !== pb[i]) return pa[i] - pb[i];
  return 0;
}

// npm's latest final release of name, or undefined.
function latestFinal(name) {
  const latest = npmView(name, 'dist-tags')?.latest;
  const m = latest && semver.exec(latest);
  return m && !m[4] ? latest : undefined;
}

// The dist-tag a version goes to, given the package's dist-tags on npm. A
// pre-release goes to next (a dev build to dev) and a final release to
// latest, unless the tag holds a newer line: a release whose X.Y.Z is older
// than the tag's goes to <tag>-X.Y (release-X.Y for latest) and leaves the
// tag alone, so publishing a patch of an earlier line never moves a tag
// back.
export function pickDistTag(version, distTags = {}) {
  const m = semver.exec(version);
  if (!m) throw new Error(`"${version}" is not a SemVer 2.0.0 version`);
  const pre = m[4];
  const tag = pre ? (pre.split('.')[0] === 'dev' ? 'dev' : 'next') : 'latest';
  const current = distTags[tag] && semver.exec(distTags[tag]);
  // latest only ever holds final releases; a pre-release there is ignored.
  if (!current || (tag === 'latest' && current[4])) return tag;
  const base = (v) => v.split(/[-+]/)[0];
  if (compareFinal(base(version), base(distTags[tag])) >= 0) return tag;
  return `${tag === 'latest' ? 'release' : tag}-${m[1]}.${m[2]}`;
}

function distTag(name, version) {
  return pickDistTag(version, npmView(name, 'dist-tags') ?? {});
}

// A final version older than npm's latest is a forgotten bump: publishing
// it would go to a release-X.Y dist-tag, never to latest.
function check() {
  const problems = [];
  for (const { json } of published()) {
    const { name, version } = json;
    if (semver.exec(version)[4]) continue;
    const latest = latestFinal(name);
    if (latest && compareFinal(version, latest) < 0) {
      problems.push(`${name} is ${version}, older than ${latest}, npm's latest: bump its version`);
    } else if (latest === version) {
      console.log(`${name} ${version} is npm's latest: bump its version and CHANGELOG to publish changes`);
    } else {
      console.log(`${name} ${version}${latest ? `, npm's latest is ${latest}` : ', not on npm yet'}`);
    }
  }
  if (problems.length) fail(problems.join('\n'));
}

function publish(dir, dryRun) {
  const manifest = JSON.parse(readFileSync(join(dir, manifestFile), 'utf8'));
  for (const { name, version, file } of manifest) {
    if (npmView(`${name}@${version}`, 'version') === version) {
      console.log(`::notice::${name}@${version} is on npm already: skipping it.`);
      continue;
    }
    const tag = distTag(name, version);
    const args = ['publish', resolve(dir, file), '--access', 'public', '--tag', tag];
    // npm attests a trusted publish without being asked; --provenance makes
    // the publish fail instead of going out without an attestation.
    args.push(...(dryRun ? ['--dry-run'] : ['--provenance']));
    console.log(`${dryRun ? 'Dry run: ' : ''}publishing ${name}@${version} with dist-tag ${tag}`);
    run('npm', args);
  }
}

// Run as a script, not when imported by the tests.
if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  main(process.argv.slice(2));
}

function main([cmd, ...args]) {
  const usage =
    'usage: npm-packages.mjs list | check | pack <dir> [name...] | publish <dir> [--dry-run]';
  switch (cmd) {
    case 'list':
      for (const p of published()) console.log(p.json.name);
      break;
    case 'check':
      check();
      break;
    case 'pack':
      if (args.length < 1) fail(usage);
      pack(resolve(args[0]), args.slice(1));
      break;
    case 'publish':
      if (args.length < 1 || args.length > 2 || (args[1] && args[1] !== '--dry-run')) fail(usage);
      publish(args[0], args[1] === '--dry-run');
      break;
    default:
      fail(usage);
  }
}
