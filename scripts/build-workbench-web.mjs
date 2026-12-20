#!/usr/bin/env node
/**
 * Builds the pure Workbench Host Kernel SPA (`pkg/workbench/webui/dist`), the standalone
 * StarterHub showcase SPA (`examples/starter-app/webui/dist`), and optional pilot apps
 * (such as `examples/schedule-workbench/webui/dist`) using esbuild + Tailwind CSS v4,
 * asserting that the pure kernel frontend stays strictly below the 250 KiB gzipped budget.
 */

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import zlib from 'node:zlib'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const requireFromRoot = createRequire(import.meta.url)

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

function loadTailwindModule() {
  const candidates = [
    path.join(repoRoot, 'web/node_modules/tailwindcss'),
    path.join(repoRoot, 'node_modules/tailwindcss'),
    '/app/node_modules/tailwindcss',
  ]
  for (const dir of candidates) {
    const pkgPath = path.join(dir, 'package.json')
    if (fs.existsSync(pkgPath)) {
      const req = createRequire(pkgPath)
      return { mod: req('tailwindcss'), dir }
    }
  }
  return null
}

function walkSourceFiles(dir, out = []) {
  if (!fs.existsSync(dir)) return out
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    if (ent.name === 'node_modules' || ent.name === 'dist') continue
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) walkSourceFiles(full, out)
    else if (/\.(ts|tsx|js|jsx|html)$/.test(ent.name)) out.push(full)
  }
  return out
}

function extractTailwindCandidates(files) {
  const set = new Set()
  const tokenRe = /[A-Za-z0-9_:/\-[\].%!]+/g
  for (const fp of files) {
    const src = fs.readFileSync(fp, 'utf8')
    let m
    while ((m = tokenRe.exec(src)) !== null) {
      const tok = m[0]
      if (tok.length >= 2 && tok.length <= 80) set.add(tok)
    }
  }
  return Array.from(set)
}

const esbuildBin = findEsbuildBin()
const twInfo = loadTailwindModule()
const GZIP_BUDGET_BYTES = 250 * 1024 // 250 KiB strict kernel ceiling

const pathsMap = {
  '@workbench/sdk': ['./packages/sdk/src/index.ts'],
  '@workbench/ui': ['./packages/ui/src/index.tsx'],
  '@workbench/ui/styles.css': ['./packages/ui/src/styles.css'],
  '@workbench/shell': ['./packages/shell/src/index.tsx'],
}
if (fs.existsSync(path.join(repoRoot, 'modules/schedule/web/src/index.tsx'))) {
  pathsMap['@workbench-modules/schedule'] = ['./modules/schedule/web/src/index.tsx']
}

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
        paths: pathsMap,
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
    scanDirs: [path.join(repoRoot, 'packages/ui/src'), path.join(repoRoot, 'packages/shell/src')],
    title: 'Workbench Host',
    enforceBudget: true,
  },
]

if (fs.existsSync(path.join(repoRoot, 'examples/starter-app/web/src/main.tsx'))) {
  targets.push({
    name: 'StarterHub Showcase App UI',
    entry: path.join(repoRoot, 'examples/starter-app/web/src/main.tsx'),
    outDir: path.join(repoRoot, 'examples/starter-app/webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'examples/starter-app/web/src'),
    ],
    title: 'StarterHub',
    enforceBudget: false,
  })
} else if (fs.existsSync(path.join(repoRoot, 'web/src/main.tsx')) && !fs.existsSync(path.join(repoRoot, 'web/src/modules/notes'))) {
  // Exported standalone starter template layout
  targets.push({
    name: 'Starter App UI',
    entry: path.join(repoRoot, 'web/src/main.tsx'),
    outDir: path.join(repoRoot, 'webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'web/src'),
    ],
    title: 'StarterHub',
    enforceBudget: false,
  })
}

if (fs.existsSync(path.join(repoRoot, 'examples/schedule-workbench/web/src/main.tsx'))) {
  targets.push({
    name: 'Schedule Workbench 1:1 Pilot UI',
    entry: path.join(repoRoot, 'examples/schedule-workbench/web/src/main.tsx'),
    outDir: path.join(repoRoot, 'examples/schedule-workbench/webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'modules/schedule/web/src'),
      path.join(repoRoot, 'examples/schedule-workbench/web/src'),
    ],
    title: 'Workbench · 日程与待办验证台',
    enforceBudget: false,
  })
}

async function compileStylesForTarget(scanDirs, outCssPath) {
  const rawStyles = fs.readFileSync(path.join(repoRoot, 'packages/ui/src/styles.css'), 'utf8')
  if (!twInfo) {
    fs.writeFileSync(outCssPath, rawStyles.replace('@import "tailwindcss";', ''), 'utf8')
    return
  }
  const twIndexCss = fs.readFileSync(path.join(twInfo.dir, 'index.css'), 'utf8')
  const mergedInput = rawStyles.replace('@import "tailwindcss";', twIndexCss)
  const compiler = await twInfo.mod.compile(mergedInput, {
    loadStylesheet: async (id, base) => {
      const p = id === 'tailwindcss' ? path.join(twInfo.dir, 'index.css') : path.resolve(base, id)
      return { path: p, base: path.dirname(p), content: fs.readFileSync(p, 'utf8') }
    },
  })
  const sourceFiles = scanDirs.flatMap((d) => walkSourceFiles(d))
  const candidates = extractTailwindCandidates(sourceFiles)
  const builtCss = compiler.build(candidates)
  const tmpRawCss = `${outCssPath}.raw.css`
  fs.writeFileSync(tmpRawCss, builtCss, 'utf8')
  try {
    execFileSync(esbuildBin, [tmpRawCss, '--minify', `--outfile=${outCssPath}`], { stdio: 'pipe' })
  } finally {
    fs.rmSync(tmpRawCss, { force: true })
  }
}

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

    // Bundle JS with an empty virtual loader for styles.css since we emit compiled Tailwind v4 CSS directly to app.css
    const tmpShimDir = path.join(repoRoot, 'packages/.css-shim')
    fs.mkdirSync(tmpShimDir, { recursive: true })
    const emptyCss = path.join(tmpShimDir, 'empty.css')
    fs.writeFileSync(emptyCss, '/* compiled via tailwind v4 */', 'utf8')
    const targetTsconfig = path.join(tmpShimDir, 'tsconfig.json')
    fs.writeFileSync(
      targetTsconfig,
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
              ...pathsMap,
              '@workbench/ui/styles.css': ['./packages/.css-shim/empty.css'],
            },
          },
        },
        null,
        2,
      ),
    )

    try {
      execFileSync(
        esbuildBin,
        [
          t.entry,
          '--bundle',
          '--minify',
          '--format=esm',
          '--target=es2022',
          '--jsx=automatic',
          `--tsconfig=${targetTsconfig}`,
          `--outfile=${path.join(assetsDir, 'app.js')}`,
        ],
        {
          cwd: repoRoot,
          env: { ...process.env, NODE_PATH: nodePaths },
          stdio: 'inherit',
        },
      )
    } finally {
      fs.rmSync(tmpShimDir, { recursive: true, force: true })
    }

    await compileStylesForTarget(t.scanDirs, path.join(assetsDir, 'app.css'))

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
