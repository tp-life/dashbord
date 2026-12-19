#!/usr/bin/env node
/**
 * Builds the pure Workbench Host Kernel SPA (`pkg/workbench/webui/dist`) and the standalone
 * StarterHub showcase SPA (`examples/starter-app/webui/dist`) using esbuild, asserting that the
 * pure kernel frontend stays strictly below the 250 KB gzipped budget.
 */

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import zlib from 'node:zlib'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

function findEsbuildBin() {
  const candidates = [
    path.join(repoRoot, 'web/node_modules/.bin/esbuild'),
    path.join(repoRoot, 'node_modules/.bin/esbuild'),
    '/app/node_modules/.bin/esbuild',
  ]
  for (const c of candidates) {
    if (fs.existsSync(c)) return c
  }
  return 'esbuild'
}

const esbuildBin = findEsbuildBin()
const GZIP_BUDGET_BYTES = 250 * 1024 // 250 KiB strict kernel ceiling

// Generate temporary tsconfig with workspace path aliases so esbuild resolves @workbench/* cleanly
// without requiring a root node_modules install first.
const tmpTsconfig = path.join(repoRoot, 'packages/.tsconfig.build.json')
fs.writeFileSync(
  tmpTsconfig,
  JSON.stringify(
    {
      compilerOptions: {
        target: 'ES2022',
        module: 'ESNext',
        moduleResolution: 'bundler',
        jsx: 'react-jsx',
        strict: true,
        baseUrl: repoRoot,
        paths: {
          '@workbench/sdk': ['./packages/sdk/src/index.ts'],
          '@workbench/ui': ['./packages/ui/src/index.tsx'],
          '@workbench/ui/styles.css': ['./packages/ui/src/styles.css'],
          '@workbench/shell': ['./packages/shell/src/index.tsx'],
        },
      },
    },
    null,
    2,
  ),
)

const targets = [
  {
    name: 'Workbench Blank Host Kernel UI',
    entry: path.join(repoRoot, 'packages/shell/src/standalone.tsx'),
    outDir: path.join(repoRoot, 'pkg/workbench/webui/dist'),
    title: 'Workbench Host',
    enforceBudget: true,
  },
  {
    name: 'StarterHub Showcase App UI',
    entry: path.join(repoRoot, 'examples/starter-app/web/src/main.tsx'),
    outDir: path.join(repoRoot, 'examples/starter-app/webui/dist'),
    title: 'StarterHub',
    enforceBudget: true,
  },
]

try {
  for (const t of targets) {
    const assetsDir = path.join(t.outDir, 'assets')
    fs.rmSync(t.outDir, { recursive: true, force: true })
    fs.mkdirSync(assetsDir, { recursive: true })

    const nodePaths = [
      process.env.NODE_PATH || '',
      path.join(repoRoot, 'web/node_modules'),
      '/app/node_modules',
    ]
      .filter(Boolean)
      .join(path.delimiter)

    execFileSync(
      esbuildBin,
      [
        t.entry,
        '--bundle',
        '--minify',
        '--format=esm',
        '--target=es2022',
        '--jsx=automatic',
        `--tsconfig=${tmpTsconfig}`,
        `--outfile=${path.join(assetsDir, 'app.js')}`,
      ],
      {
        cwd: repoRoot,
        env: { ...process.env, NODE_PATH: nodePaths },
        stdio: 'inherit',
      },
    )

    const html = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>${t.title}</title>
    <link rel="stylesheet" href="/assets/app.css" />
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/assets/app.js"></script>
  </body>
</html>
`
    fs.writeFileSync(path.join(t.outDir, 'index.html'), html, 'utf8')

    // Compute raw + gzipped sizes across generated assets
    let totalRaw = 0
    let totalGz = 0
    for (const file of fs.readdirSync(assetsDir)) {
      const fp = path.join(assetsDir, file)
      const buf = fs.readFileSync(fp)
      totalRaw += buf.length
      totalGz += zlib.gzipSync(buf, { level: 9 }).length
    }
    const kbRaw = (totalRaw / 1024).toFixed(1)
    const kbGz = (totalGz / 1024).toFixed(1)
    console.log(`[build-workbench-web] ${t.name}: raw=${kbRaw} KiB, gzip=${kbGz} KiB -> ${path.relative(repoRoot, t.outDir)}`)

    if (t.enforceBudget && totalGz > GZIP_BUDGET_BYTES) {
      throw new Error(
        `${t.name} exceeded kernel gzip budget: ${kbGz} KiB > ${(GZIP_BUDGET_BYTES / 1024).toFixed(0)} KiB`,
      )
    }
  }
} finally {
  fs.rmSync(tmpTsconfig, { force: true })
}
