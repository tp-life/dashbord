#!/usr/bin/env node
/**
 * Builds publishable ESM + TypeScript declaration artifacts for the Workbench frontend packages:
 *   - packages/sdk/dist/{index.js, index.d.ts}
 *   - packages/ui/dist/{index.js, index.d.ts, styles.css}
 *   - packages/shell/dist/{index.js, standalone.js, index.d.ts, standalone.d.ts}
 *
 * Uses esbuild + tsc from web/node_modules (works under strict pnpm virtual stores).
 */

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

function tryLoad(pkgJsonPath, modId) {
  if (!fs.existsSync(pkgJsonPath)) return null
  try {
    const real = fs.realpathSync(pkgJsonPath)
    return createRequire(real)(modId)
  } catch {
    return null
  }
}

function loadEsbuild() {
  for (const p of [
    path.join(repoRoot, 'web/node_modules/esbuild/package.json'),
    path.join(repoRoot, 'web/node_modules/vite/package.json'),
    path.join(repoRoot, 'node_modules/esbuild/package.json'),
  ]) {
    const mod = tryLoad(p, 'esbuild')
    if (mod) return mod
  }
  const pnpmDir = path.join(repoRoot, 'web/node_modules/.pnpm')
  if (fs.existsSync(pnpmDir)) {
    for (const ent of fs.readdirSync(pnpmDir).sort().reverse()) {
      if (!ent.startsWith('esbuild@')) continue
      const mod = tryLoad(path.join(pnpmDir, ent, 'node_modules/esbuild/package.json'), 'esbuild')
      if (mod) return mod
    }
  }
  throw new Error('esbuild not found; run `pnpm --dir web install` first')
}

function findTscBin() {
  for (const p of [
    path.join(repoRoot, 'web/node_modules/.bin/tsc'),
    path.join(repoRoot, 'node_modules/.bin/tsc'),
  ]) {
    if (fs.existsSync(p)) return p
  }
  throw new Error('tsc not found; run `pnpm --dir web install` first')
}

const esbuild = loadEsbuild()
const tscBin = findTscBin()

const externalDeps = [
  'react',
  'react-dom',
  'react/jsx-runtime',
  'lucide-react',
  '@workbench/sdk',
  '@workbench/ui',
  '@workbench/ui/styles.css',
  '@workbench/shell',
]

const packages = [
  {
    name: '@workbench/sdk',
    dir: path.join(repoRoot, 'packages/sdk'),
    entries: { index: 'src/index.ts' },
  },
  {
    name: '@workbench/ui',
    dir: path.join(repoRoot, 'packages/ui'),
    entries: { index: 'src/index.tsx' },
    copyFiles: [['src/styles.css', 'dist/styles.css']],
  },
  {
    name: '@workbench/shell',
    dir: path.join(repoRoot, 'packages/shell'),
    entries: { index: 'src/index.tsx', standalone: 'src/standalone.tsx' },
  },
]

const tmpTsconfig = path.join(repoRoot, 'packages/.tsconfig.pkgbuild.json')

try {
  for (const pkg of packages) {
    const distDir = path.join(pkg.dir, 'dist')
    fs.rmSync(distDir, { recursive: true, force: true })
    fs.mkdirSync(distDir, { recursive: true })

    const entryPoints = Object.fromEntries(
      Object.entries(pkg.entries).map(([k, v]) => [k, path.join(pkg.dir, v)]),
    )

    await esbuild.build({
      absWorkingDir: pkg.dir,
      entryPoints,
      bundle: true,
      format: 'esm',
      target: 'es2022',
      jsx: 'automatic',
      sourcemap: true,
      external: externalDeps,
      outdir: distDir,
      entryNames: '[name]',
      logLevel: 'warning',
    })

    for (const [srcRel, dstRel] of pkg.copyFiles || []) {
      fs.copyFileSync(path.join(pkg.dir, srcRel), path.join(pkg.dir, dstRel))
    }

    // Emit TypeScript declaration files (.d.ts)
    const tsconfig = {
      compilerOptions: {
        target: 'ES2022',
        module: 'ESNext',
        moduleResolution: 'bundler',
        jsx: 'react-jsx',
        strict: true,
        skipLibCheck: true,
        declaration: true,
        emitDeclarationOnly: true,
        rootDir: path.join(pkg.dir, 'src'),
        outDir: distDir,
        baseUrl: repoRoot,
        typeRoots: [path.join(repoRoot, 'web/node_modules/@types')],
        paths: {
          '@workbench/sdk': ['./packages/sdk/dist/index.d.ts'],
          '@workbench/ui': ['./packages/ui/dist/index.d.ts'],
          '@workbench/shell': ['./packages/shell/dist/index.d.ts'],
          react: ['./web/node_modules/@types/react'],
          'react-dom': ['./web/node_modules/@types/react-dom'],
          'lucide-react': ['./web/node_modules/lucide-react'],
        },
      },
      include: [path.join(pkg.dir, 'src/**/*')],
    }
    fs.writeFileSync(tmpTsconfig, JSON.stringify(tsconfig, null, 2))
    execFileSync(tscBin, ['-p', tmpTsconfig], { cwd: repoRoot, stdio: 'inherit' })

    const files = fs.readdirSync(distDir).sort()
    console.log(`[build-workbench-packages] ${pkg.name}: built ${files.length} files -> ${path.relative(repoRoot, distDir)}`)
  }
} finally {
  fs.rmSync(tmpTsconfig, { force: true })
}
