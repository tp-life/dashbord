#!/usr/bin/env node
/**
 * Standalone Starter Template Exporter (`scripts/export-starter-template.mjs`, Architecture Plan §3.1 & §9 Phase 4).
 *
 * Exports the extracted Workbench Host Kernel (`pkg/workbench` + `packages/{sdk,ui,shell}` +
 * `/sdk/dashbord-embed-sdk.js`) together with `examples/starter-app` into a clean, standalone
 * directory (`dist/workbench-starter-template`) ready to publish as a GitHub Template Repository
 * (`Use this template`) with ZERO imports or files from `dashbord/internal/*` or `web/src/modules/*`.
 *
 * Usage:
 *   node scripts/export-starter-template.mjs
 *   node scripts/export-starter-template.mjs --out dist/workbench-starter-template --module github.com/acme/my-workbench
 */

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

const SOURCE_REPO_MOD = 'github.com/tp-life/dashbord'
const SOURCE_KERNEL_MOD = `${SOURCE_REPO_MOD}/pkg/workbench`
const SOURCE_STARTER_MOD = `${SOURCE_REPO_MOD}/examples/starter-app`

function parseArgs(argv) {
  let outDir = path.join(repoRoot, 'dist/workbench-starter-template')
  let targetMod = 'github.com/tp-life/workbench-starter-template'
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]
    if (a === '--out' && argv[i + 1]) outDir = path.resolve(argv[++i])
    else if (a === '--module' && argv[i + 1]) targetMod = argv[++i].trim()
    else if (a === '--help' || a === '-h') {
      console.log('Usage: node scripts/export-starter-template.mjs [--out <dir>] [--module <go-module-path>]')
      process.exit(0)
    }
  }
  return { outDir, targetMod }
}

function copyTree(srcDir, dstDir, transformFn) {
  if (!fs.existsSync(srcDir)) {
    throw new Error(`Missing required source directory: ${srcDir}`)
  }
  fs.mkdirSync(dstDir, { recursive: true })
  for (const ent of fs.readdirSync(srcDir, { withFileTypes: true })) {
    if (ent.name === 'node_modules' || ent.name === '.DS_Store') continue
    const srcPath = path.join(srcDir, ent.name)
    const dstPath = path.join(dstDir, ent.name)
    if (ent.isDirectory()) {
      copyTree(srcPath, dstPath, transformFn)
    } else if (transformFn && /\.(go|mod|md|json|ts|tsx|mjs|yml|yaml)$/.test(ent.name)) {
      const content = fs.readFileSync(srcPath, 'utf8')
      fs.writeFileSync(dstPath, transformFn(content, srcPath))
    } else {
      fs.copyFileSync(srcPath, dstPath)
    }
  }
}

const { outDir, targetMod } = parseArgs(process.argv.slice(2))
const targetKernelMod = `${targetMod}/pkg/workbench`

const rewriteGoImports = (text) =>
  text
    .replaceAll(SOURCE_STARTER_MOD, targetMod)
    .replaceAll(SOURCE_KERNEL_MOD, targetKernelMod)

fs.rmSync(outDir, { recursive: true, force: true })
fs.mkdirSync(outDir, { recursive: true })

// 1. Copy Go Host Kernel (`pkg/workbench`)
copyTree(path.join(repoRoot, 'pkg/workbench'), path.join(outDir, 'pkg/workbench'), rewriteGoImports)

// 2. Copy Frontend Kernel Workspace (`packages/{sdk,ui,shell}` + `pnpm-workspace.yaml`)
fs.mkdirSync(path.join(outDir, 'packages'), { recursive: true })
if (fs.existsSync(path.join(repoRoot, 'packages/pnpm-workspace.yaml'))) {
  fs.copyFileSync(
    path.join(repoRoot, 'packages/pnpm-workspace.yaml'),
    path.join(outDir, 'packages/pnpm-workspace.yaml'),
  )
}
for (const pkg of ['sdk', 'ui', 'shell']) {
  copyTree(path.join(repoRoot, 'packages', pkg), path.join(outDir, 'packages', pkg))
}

// 3. Copy Embed SDK declarations (`sdk/dashbord-embed-sdk.{js,d.ts}`)
fs.mkdirSync(path.join(outDir, 'sdk'), { recursive: true })
for (const sdkFile of ['dashbord-embed-sdk.js', 'dashbord-embed-sdk.d.ts']) {
  const srcSdk = path.join(repoRoot, 'sdk', sdkFile)
  if (fs.existsSync(srcSdk)) {
    fs.copyFileSync(srcSdk, path.join(outDir, 'sdk', sdkFile))
  }
}

// 4. Copy Starter App modules, web frontend, embedded webui, and cmd/starter-app entrypoint
const starterSrc = path.join(repoRoot, 'examples/starter-app')
copyTree(path.join(starterSrc, 'modules'), path.join(outDir, 'modules'), rewriteGoImports)
copyTree(path.join(starterSrc, 'web'), path.join(outDir, 'web'), rewriteGoImports)
copyTree(path.join(starterSrc, 'webui'), path.join(outDir, 'webui'), rewriteGoImports)

fs.mkdirSync(path.join(outDir, 'cmd/starter-app'), { recursive: true })
const mainGo = fs.readFileSync(path.join(starterSrc, 'main.go'), 'utf8')
fs.writeFileSync(path.join(outDir, 'cmd/starter-app/main.go'), rewriteGoImports(mainGo))

if (fs.existsSync(path.join(starterSrc, 'distro.example.json'))) {
  fs.copyFileSync(path.join(starterSrc, 'distro.example.json'), path.join(outDir, 'distro.example.json'))
}

// 5. Generate standalone root go.mod & go.sum
const rawStarterMod = fs.readFileSync(path.join(starterSrc, 'go.mod'), 'utf8')
const exportedGoMod = rewriteGoImports(rawStarterMod).replace(
  /replace\s+\S+\s+=>\s+\.\.\/\.\.\/pkg\/workbench/,
  `replace ${targetKernelMod} => ./pkg/workbench`,
)
fs.writeFileSync(path.join(outDir, 'go.mod'), exportedGoMod)
if (fs.existsSync(path.join(starterSrc, 'go.sum'))) {
  fs.copyFileSync(path.join(starterSrc, 'go.sum'), path.join(outDir, 'go.sum'))
}

// 6. Copy & adapt build/guardrail scripts
fs.mkdirSync(path.join(outDir, 'scripts'), { recursive: true })
const rawBuildWeb = fs.readFileSync(path.join(repoRoot, 'scripts/build-workbench-web.mjs'), 'utf8')
fs.writeFileSync(
  path.join(outDir, 'scripts/build-workbench-web.mjs'),
  rawBuildWeb
    .replaceAll('examples/starter-app/web/src/main.tsx', 'web/src/main.tsx')
    .replaceAll('examples/starter-app/webui/dist', 'webui/dist'),
)
fs.copyFileSync(
  path.join(repoRoot, 'scripts/check-kernel-boundary.mjs'),
  path.join(outDir, 'scripts/check-kernel-boundary.mjs'),
)
fs.copyFileSync(
  path.join(repoRoot, 'scripts/build-desktop-brand.mjs'),
  path.join(outDir, 'scripts/build-desktop-brand.mjs'),
)

// 7. Write standalone Makefile, .gitignore, GitHub Actions CI, and README.md
fs.writeFileSync(
  path.join(outDir, 'Makefile'),
  [
    '.PHONY: build run test check-kernel-boundary build-web build-desktop-brand clean',
    '',
    'VERSION ?= 0.1.0',
    'LDFLAGS := -s -w -X main.version=$(VERSION)',
    '',
    'build-web:',
    '\tnode scripts/build-workbench-web.mjs',
    '',
    'build:',
    '\t@mkdir -p bin',
    '\tCGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/starter-app ./cmd/starter-app',
    '',
    'run: build',
    '\t./bin/starter-app',
    '',
    'test:',
    '\tcd pkg/workbench && go test ./...',
    '\tgo test ./...',
    '',
    'check-kernel-boundary:',
    '\tnode scripts/check-kernel-boundary.mjs',
    '',
    'build-desktop-brand:',
    '\tnode scripts/build-desktop-brand.mjs --brand distro.example.json --dry-run',
    '',
    'clean:',
    '\trm -rf bin dist',
    '',
  ].join('\n'),
)

fs.writeFileSync(
  path.join(outDir, '.gitignore'),
  ['bin/', 'dist/', 'node_modules/', '*.db', '*.db-wal', '*.db-shm', '.DS_Store', ''].join('\n'),
)

fs.mkdirSync(path.join(outDir, '.github/workflows'), { recursive: true })
fs.writeFileSync(
  path.join(outDir, '.github/workflows/ci.yml'),
  [
    'name: Starter CI',
    '',
    'on:',
    '  push:',
    '    branches: [main]',
    '  pull_request:',
    '',
    'jobs:',
    '  verify:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - uses: actions/checkout@v4',
    '      - uses: actions/setup-node@v4',
    '        with:',
    '          node-version: 22',
    '      - uses: actions/setup-go@v5',
    '        with:',
    '          go-version-file: go.mod',
    '      - name: Check kernel boundaries & bundle budget',
    '        run: make check-kernel-boundary',
    '      - name: Run kernel & module tests',
    '        run: make test',
    '      - name: Build single-binary starter app',
    '        run: make build',
    '',
  ].join('\n'),
)

fs.writeFileSync(
  path.join(outDir, 'README.md'),
  [
    '# Workbench Starter Template',
    '',
    '基于 **Workbench Host Kernel** 导出的独立单文件全栈工作台工程模板（Go + SQLite WAL + React 19 + CapabilityBroker + 多端加密同步集合）。',
    '',
    '## 目录结构',
    '',
    '- `cmd/starter-app/main.go` — 自定义品牌配置（`BrandConfig`）、独立端口与数据目录（默认 `~/.starter-hub/starter-hub.db`）及模块装配入口',
    '- `modules/bookmarks` — 含模块级独立 SQLite 表迁移（`_module_schema_versions`）与跨模块能力注册（`bookmarks.quick_save.v1`）的后端模块示例',
    '- `modules/pomodoro` — 基于 Tier 2 免建表结构化集合（`module_records`）与全局三轨媒体服务的专注计时模块示例',
    '- `web/` — 使用 `@workbench/sdk`、`@workbench/ui`、`@workbench/shell` 的前端模块与插槽扩展示例',
    '- `pkg/workbench` — 零业务耦合的 Go 宿主微内核',
    '- `packages/{sdk,ui,shell}` — 零重型编辑器依赖的前端壳层与 SDK（空白宿主 Gzip < 250 KiB）',
    '- `sdk/dashbord-embed-sdk.js` — 严格沙箱 Iframe `postMessage` 混合桥接脚本',
    '- `distro.example.json` — 零 Go 代码声明式发行版示例配置',
    '',
    '## 快速开始',
    '',
    '```bash',
    'make check-kernel-boundary',
    'make test',
    'make run',
    '```',
    '',
  ].join('\n'),
)

console.log(`==> Exported standalone starter repository template`)
console.log(`    target Go module : ${targetMod}`)
console.log(`    output directory : ${path.relative(repoRoot, outDir) || outDir}`)
