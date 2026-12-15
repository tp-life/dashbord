/**
 * Builds the Dashbord ESM plugin bundle (`dist/index.js` + `dist/style.css`)
 * and optionally packages an installable `.zip` under `release/`.
 *
 * Usage:
 *   node scripts/build.mjs          # build dist/ (for dev-dir hot reload)
 *   node scripts/build.mjs --pack   # build dist/ + package release/qiaomu-cover-design-<ver>.zip
 */

import { build } from 'esbuild';
import { execFileSync } from 'node:child_process';
import { copyFile, mkdir, readFile, rm, stat, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(HERE, '..');
const DIST = path.join(ROOT, 'dist');
const RELEASE = path.join(ROOT, 'release');
const PACK = process.argv.includes('--pack');

const manifestRaw = await readFile(path.join(ROOT, 'manifest.json'), 'utf8');
const manifest = JSON.parse(manifestRaw);

await rm(DIST, { recursive: true, force: true });
await mkdir(path.join(DIST, 'assets'), { recursive: true });

// 1. Bundle browser ES module entrypoint
await build({
  entryPoints: [path.join(ROOT, 'src/dashbord/index.ts')],
  outfile: path.join(DIST, 'index.js'),
  bundle: true,
  format: 'esm',
  platform: 'browser',
  target: 'chrome120',
  minify: true,
  sourcemap: false,
  loader: {
    '.css': 'text',
    '.gz': 'binary',
    '.svg': 'text',
  },
  define: {
    'process.env.NODE_ENV': '"production"',
  },
  legalComments: 'eof',
});

// 2. Concatenate scoped stylesheets into dist/style.css
const [harnessCss, originalCss, dashbordCss] = await Promise.all([
  readFile(path.join(ROOT, 'src/harness-ui.css'), 'utf8'),
  readFile(path.join(ROOT, 'src/original/styles.css'), 'utf8'),
  readFile(path.join(ROOT, 'src/dashbord/dashbord.css'), 'utf8'),
]);
const mergedCss = [
  '/* Qiaomu Cover Design for Dashbord — bundled plugin styles */',
  harnessCss,
  originalCss,
  dashbordCss,
].join('\n\n');
await writeFile(path.join(DIST, 'style.css'), mergedCss, 'utf8');

// 3. Copy icon, notices, and write self-contained dist/manifest.json (so dist/ can be zipped or loaded directly)
await copyFile(path.join(ROOT, 'assets/logo.svg'), path.join(DIST, 'assets/logo.svg'));
await copyFile(path.join(ROOT, 'LICENSE'), path.join(DIST, 'LICENSE'));
await copyFile(path.join(ROOT, 'THIRD_PARTY_NOTICES.md'), path.join(DIST, 'THIRD_PARTY_NOTICES.md'));

const distManifest = {
  ...manifest,
  entry: 'index.js',
  style: 'style.css',
  icon: 'assets/logo.svg',
};
await writeFile(path.join(DIST, 'manifest.json'), `${JSON.stringify(distManifest, null, 2)}\n`, 'utf8');

const jsSize = (await stat(path.join(DIST, 'index.js'))).size;
const cssSize = (await stat(path.join(DIST, 'style.css'))).size;
console.log(
  `Built ${manifest.id}@${manifest.version} -> dist/index.js (${(jsSize / 1024 / 1024).toFixed(2)} MiB) + dist/style.css (${(cssSize / 1024).toFixed(1)} KiB)`,
);

if (PACK) {
  await mkdir(RELEASE, { recursive: true });
  const zipName = `${manifest.id}-${manifest.version}.zip`;
  const zipPath = path.join(RELEASE, zipName);
  await rm(zipPath, { force: true });
  execFileSync('zip', ['-r', '-9', '-q', zipPath, '.'], { cwd: DIST });
  const zipSize = (await stat(zipPath)).size;
  const maxBytes = 20 * 1024 * 1024;
  if (zipSize > maxBytes) {
    throw new Error(`Package exceeds Dashbord 20 MiB limit (${zipSize} bytes)`);
  }
  console.log(`Packed release/${zipName} (${(zipSize / 1024 / 1024).toFixed(2)} MiB)`);
}
