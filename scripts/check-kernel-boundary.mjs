#!/usr/bin/env node
// Verifies architectural isolation invariants of the extracted Workbench Host Kernel AND
// standalone reusable modules (`modules/*`):
//  1. pkg/workbench Go sources NEVER import dashbord/internal/* or heavy business libraries.
//  2. packages/{sdk,ui,shell}/package.json NEVER depend on heavy business frontend packages
//     (@excalidraw, @tiptap, @xterm, mermaid, pdfjs-dist, etc.).
//  3. Blank Host frontend bundle exists and stays strictly < 250 KiB gzipped.
//  4. Every standalone module under modules/<id>/ (e.g. modules/schedule) has ZERO imports
//     of dashbord/internal/*, web/src/*, or cross-module relative paths, guaranteeing 100%
//     direct reusability when split into an independent repository.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import zlib from 'node:zlib'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

const FORBIDDEN_GO_SUBSTRINGS = [
  '"dashbord/internal/',
  '"github.com/tp-life/dashbord/internal/',
  'mmcdole/gofeed',
  'go-shiori/go-readability',
  'pkg/sftp',
  'golang.org/x/crypto/ssh',
  'alecthomas/chroma',
  'microcosm-cc/bluemonday',
  'shirou/gopsutil',
]

const FORBIDDEN_NPM_PACKAGES = [
  '@excalidraw/excalidraw',
  '@tiptap/core',
  '@tiptap/react',
  '@xterm/xterm',
  'mermaid',
  'pdfjs-dist',
  'epubjs',
  'shiki',
]

function walkFiles(dir, ext) {
  const out = []
  if (!fs.existsSync(dir)) return out
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    if (ent.name === 'node_modules' || ent.name === 'dist') continue
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) {
      out.push(...walkFiles(full, ext))
    } else if (!ext || full.endsWith(ext)) {
      out.push(full)
    }
  }
  return out
}

let violations = 0
function fail(msg) {
  console.error(`  [FAIL] ${msg}`)
  violations++
}

console.log('==> 1. Checking Go Host Kernel (`pkg/workbench`) import boundaries...')
const goFiles = walkFiles(path.join(repoRoot, 'pkg/workbench'), '.go')
if (goFiles.length === 0) {
  fail('No .go files found under pkg/workbench')
}
for (const fp of goFiles) {
  const src = fs.readFileSync(fp, 'utf8')
  const rel = path.relative(repoRoot, fp)
  for (const banned of FORBIDDEN_GO_SUBSTRINGS) {
    if (src.includes(banned)) {
      fail(`${rel} imports forbidden business dependency: ${banned}`)
    }
  }
}

// Flagship business identifiers must not appear in kernel code (comments are ignored): the kernel
// reaches modules only through generic contracts (sync ModuleMeta, PendingPreviewer, Notice, ...).
const FORBIDDEN_GO_IDENTIFIERS = /\b(proxyd|Proxyd|tailscale|Tailscale|SyncMod[A-Z]\w*|TrashNote)\b/
for (const fp of goFiles) {
  if (fp.endsWith('_test.go')) continue
  const code = fs
    .readFileSync(fp, 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .split('\n')
    .map((line) => line.replace(/(^|[^:])\/\/.*$/, '$1'))
  code.forEach((line, i) => {
    const m = line.match(FORBIDDEN_GO_IDENTIFIERS)
    if (m) fail(`${path.relative(repoRoot, fp)}:${i + 1} references flagship business identifier "${m[1]}"`)
  })
}

const goModPath = path.join(repoRoot, 'pkg/workbench/go.mod')
if (!fs.existsSync(goModPath)) {
  fail('Missing pkg/workbench/go.mod')
} else {
  const kernelGoMod = fs.readFileSync(goModPath, 'utf8')
  if (!/^module\s+\S+\/pkg\/workbench\s*$/m.test(kernelGoMod)) {
    fail('pkg/workbench/go.mod does not declare an independent .../pkg/workbench Go module')
  }
  for (const banned of FORBIDDEN_GO_SUBSTRINGS) {
    if (kernelGoMod.includes(banned.replaceAll('"', ''))) {
      fail(`pkg/workbench/go.mod contains forbidden dependency: ${banned}`)
    }
  }
}

console.log('==> 2. Checking Frontend Kernel (`packages/{sdk,ui,shell}`) dependency boundaries...')
for (const pkgName of ['sdk', 'ui', 'shell']) {
  const pkgPath = path.join(repoRoot, 'packages', pkgName, 'package.json')
  if (!fs.existsSync(pkgPath)) {
    fail(`Missing ${path.relative(repoRoot, pkgPath)}`)
    continue
  }
  const pkgJson = JSON.parse(fs.readFileSync(pkgPath, 'utf8'))
  const allDeps = {
    ...(pkgJson.dependencies || {}),
    ...(pkgJson.peerDependencies || {}),
    ...(pkgJson.devDependencies || {}),
  }
  for (const banned of FORBIDDEN_NPM_PACKAGES) {
    if (banned in allDeps) {
      fail(`packages/${pkgName}/package.json depends on heavy business library ${banned}`)
    }
  }
}

for (const fp of [
  ...walkFiles(path.join(repoRoot, 'packages/sdk/src'), ''),
  ...walkFiles(path.join(repoRoot, 'packages/ui/src'), ''),
  ...walkFiles(path.join(repoRoot, 'packages/shell/src'), ''),
]) {
  const src = fs.readFileSync(fp, 'utf8')
  const rel = path.relative(repoRoot, fp)
  if (src.includes('web/src/modules/')) {
    fail(`${rel} references legacy web/src/modules/*`)
  }
  for (const banned of FORBIDDEN_NPM_PACKAGES) {
    if (src.includes(banned)) {
      fail(`${rel} imports forbidden heavy library ${banned}`)
    }
  }
}

console.log('==> 3. Checking Blank Host Kernel embedded frontend bundle size (< 250 KiB gzipped)...')
const distAssets = path.join(repoRoot, 'pkg/workbench/webui/dist/assets')
if (!fs.existsSync(distAssets)) {
  fail('pkg/workbench/webui/dist/assets is missing (run node scripts/build-workbench-web.mjs)')
} else {
  let gzBytes = 0
  for (const f of fs.readdirSync(distAssets)) {
    const buf = fs.readFileSync(path.join(distAssets, f))
    gzBytes += zlib.gzipSync(buf, { level: 9 }).length
  }
  const gzKiB = gzBytes / 1024
  console.log(`  Kernel Blank Host SPA gzipped size: ${gzKiB.toFixed(1)} KiB (limit: 250.0 KiB)`)
  if (gzBytes > 250 * 1024) {
    fail(`Kernel SPA gzipped bundle (${gzKiB.toFixed(1)} KiB) exceeds 250 KiB limit`)
  }
}

const modulesRoot = path.join(repoRoot, 'modules')
if (fs.existsSync(modulesRoot)) {
  console.log('==> 4. Checking Standalone Reusable Modules (`modules/*`) isolation boundaries...')
  const isFlagshipRepo = fs.existsSync(path.join(repoRoot, 'cmd/dashbord'))
  const rootGoModPath = path.join(repoRoot, 'go.mod')
  const hasRootGoMod = fs.existsSync(rootGoModPath)
  const FORBIDDEN_MODULE_GO_SUBSTRINGS = [
    '"dashbord/internal/',
    '"github.com/tp-life/dashbord/internal/',
  ]
  for (const ent of fs.readdirSync(modulesRoot, { withFileTypes: true })) {
    if (!ent.isDirectory()) continue
    const modDir = path.join(modulesRoot, ent.name)
    const modGoFiles = walkFiles(modDir, '.go')
    for (const fp of modGoFiles) {
      const src = fs.readFileSync(fp, 'utf8')
      const rel = path.relative(repoRoot, fp)
      for (const banned of FORBIDDEN_MODULE_GO_SUBSTRINGS) {
        if (src.includes(banned)) {
          fail(`${rel} imports monolith internal package: ${banned}`)
        }
      }
    }
    const modGoMod = path.join(modDir, 'go.mod')
    if (!fs.existsSync(modGoMod) && (isFlagshipRepo || !hasRootGoMod)) {
      fail(`Missing ${path.relative(repoRoot, modGoMod)}`)
    }
    const webSrcDir = path.join(modDir, 'web/src')
    if (fs.existsSync(webSrcDir)) {
      const resolvedWebSrc = path.resolve(webSrcDir)
      for (const fp of walkFiles(webSrcDir, '')) {
        if (!/\.(ts|tsx)$/.test(fp)) continue
        const src = fs.readFileSync(fp, 'utf8')
        const rel = path.relative(repoRoot, fp)
        const imps = [...src.matchAll(/from\s+['"]([^'"]+)['"]/g)].map((m) => m[1])
        for (const imp of imps) {
          if (imp.includes('web/src/')) {
            fail(`${rel} references monolith web/src/* via "${imp}"`)
          } else if (imp.startsWith('.')) {
            const target = path.resolve(path.dirname(fp), imp)
            if (target !== resolvedWebSrc && !target.startsWith(resolvedWebSrc + path.sep)) {
              fail(`${rel} has cross-boundary relative import "${imp}" escaping ${path.relative(repoRoot, webSrcDir)}`)
            }
          }
        }
        if (ent.name !== 'projects' && src.includes('/api/projects-hub')) {
          fail(`${rel} hardcodes monolith endpoint /api/projects-hub instead of CapabilityBroker`)
        }
      }
    }
  }
}

if (violations > 0) {
  console.error(`\nKernel & Module boundary check FAILED with ${violations} violation(s).`)
  process.exit(1)
}
console.log(`\nKernel & Module boundary check PASSED (${goFiles.length} Go kernel files + standalone modules inspected, zero leaks).`)
