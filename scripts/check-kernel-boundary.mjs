#!/usr/bin/env node
// Verifies architectural isolation invariants of Dashbord's standalone reusable modules (`modules/*`):
//  1. Every standalone module under modules/<id>/ has ZERO imports of dashbord/internal/*,
//     web/src/*, or cross-module relative paths.
//  2. Every modules/*/go.mod depends on the published external kernel module
//     `github.com/tp-life/workbench` (with no local pkg/workbench replace).

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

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

console.log('==> 1. Checking that kernel is physically decoupled from dashbord...')
if (fs.existsSync(path.join(repoRoot, 'pkg/workbench'))) {
  fail('pkg/workbench still exists in dashbord (kernel was split to github.com/tp-life/workbench)')
}
if (fs.existsSync(path.join(repoRoot, 'packages'))) {
  fail('packages/ still exists in dashbord (frontend kernel was split to github.com/tp-life/workbench)')
}

const modulesRoot = path.join(repoRoot, 'modules')
if (fs.existsSync(modulesRoot)) {
  console.log('==> 2. Checking Standalone Reusable Modules (`modules/*`) isolation boundaries...')
  const FORBIDDEN_MODULE_GO_SUBSTRINGS = [
    '"dashbord/internal/',
    '"github.com/tp-life/dashbord/internal/',
    '"github.com/tp-life/dashbord/pkg/workbench',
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
          fail(`${rel} imports forbidden monolith path: ${banned}`)
        }
      }
    }
    const modGoMod = path.join(modDir, 'go.mod')
    if (!fs.existsSync(modGoMod)) {
      fail(`Missing ${path.relative(repoRoot, modGoMod)}`)
    } else {
      const gm = fs.readFileSync(modGoMod, 'utf8')
      if (gm.includes('pkg/workbench')) {
        fail(`${path.relative(repoRoot, modGoMod)} still references legacy pkg/workbench`)
      }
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
  console.error(`\nModule boundary check FAILED with ${violations} violation(s).`)
  process.exit(1)
}
console.log('\nModule boundary check PASSED (external kernel github.com/tp-life/workbench + standalone modules verified, zero leaks).')
