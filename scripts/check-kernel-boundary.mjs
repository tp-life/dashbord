#!/usr/bin/env node
// 业务模块边界检查涵盖内核拆分、Go 源文件与测试依赖、数据归属、前端与声明。
// 已整改的模块在两端禁止契约及类型导入。其余旧契约待逐项移除，不能作为新增依赖的依据。
// 历史基线只允许缩减，不能恢复已经清空的检查项。

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const baselinePath = path.join(__dirname, 'module-boundary-baseline.json')
const pruneBaseline = process.argv.includes('--prune-baseline')

const SHARED_LIBS = new Set(['hostkit'])
const CONTRACT_ALLOWED_IMPORTS = new Set(['github.com/tp-life/workbench/broker'])
// 双向拦截已解除的契约和类型依赖。其余模块的遗留引用只作为后续整改范围，不能新增。
const STRICT_ZERO_CROSS_MODULE = new Set(['notes', 'projects', 'deploy', 'frp', 'localsvc', 'market', 'portfolio'])

// 学习和相关来源的双向约束覆盖测试、转导、动态引用和清单。只允许各自定义的公开消息及通用基础库。
for (const id of ['practice', 'codelab', 'books', 'rss', 'collect', 'hot']) STRICT_ZERO_CROSS_MODULE.add(id)

// Table names a module owns besides "<id>_*" and "<id>" (tables that predate the prefix rule).
const LEGACY_TABLES = {
  assets: { prefixes: ['asset_'], names: [] },
  books: { prefixes: ['book_'], names: [] },
  deploy: { prefixes: [], names: ['hosts', 'deployments', 'artifacts', 'init_scripts', 'releases', 'host_local_overrides'] },
  localsvc: { prefixes: ['local_'], names: [] },
  warnings: { prefixes: ['warning_'], names: [] },
}
// Host (flagship / kernel) tables no module may query directly.
const HOST_TABLES = {
  prefixes: ['sync_', 'plugin_', 'connector_', '_module_schema'],
  names: ['app_settings', 'settings', 'features_local', 'activity_events', 'module_records', 'module_blobs', 'api_tokens', 'idempotency_keys', 'panel_settings'],
}

let violations = 0
function fail(msg) {
  console.error(`  [FAIL] ${msg}`)
  violations++
}

function walkFiles(dir, test, skip = new Set(['node_modules', 'dist', 'testdata'])) {
  const out = []
  if (!fs.existsSync(dir)) return out
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    if (skip.has(ent.name)) continue
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) out.push(...walkFiles(full, test, skip))
    else if (test(full)) out.push(full)
  }
  return out
}

const baseline = fs.existsSync(baselinePath) ? JSON.parse(fs.readFileSync(baselinePath, 'utf8')) : {}
const LOCKED_SECTIONS = ['go_imports', 'tables', 'web_imports']
for (const section of LOCKED_SECTIONS) {
  for (const key of baseline[section] || []) {
    fail(`baseline section "${section}" is locked at zero (Phase 2D / 3D), remove [${section}: ${key}] and fix the crossing`)
  }
}
const seen = { go_imports: new Set(), tables: new Set(), web_imports: new Set() }
/** Records a violation that is tolerated when listed in the baseline section. */
function violation(section, key, msg) {
  seen[section].add(key)
  if (!(baseline[section] || []).includes(key)) fail(`${msg}  [${section}: ${key}]`)
}

const modulesRoot = path.join(repoRoot, 'modules')
const moduleIds = fs.existsSync(modulesRoot)
  ? fs.readdirSync(modulesRoot, { withFileTypes: true }).filter((e) => e.isDirectory()).map((e) => e.name).sort()
  : []

// ---------------------------------------------------------------- 1. layout
console.log('==> 1. Kernel decoupling and single root go.mod...')
if (fs.existsSync(path.join(repoRoot, 'pkg/workbench'))) fail('pkg/workbench still exists (the kernel lives in github.com/tp-life/workbench)')
if (fs.existsSync(path.join(repoRoot, 'packages'))) fail('packages/ still exists (the frontend kernel lives in github.com/tp-life/workbench)')
for (const id of moduleIds) {
  for (const f of ['go.mod', 'go.sum']) {
    if (fs.existsSync(path.join(modulesRoot, id, f))) fail(`modules/${id}/${f} exists: business modules share the root go.mod`)
  }
}

// 共享库可被任何业务模块引入，因此单看依赖方向无法阻止部署模型再次迁回共享库。
// 同时检查普通声明与分组类型声明中的结构体和别名，不放行测试目录里的共享实现。
const ownerTypes = /^(?:type\s+|[ \t]+)(HostInput|HostComponents|ComponentStatus|HostActionsPrefs|HostActionsSettings|InstalledTools|Deployment|Release|ProjectRef|InitScript|EnvVar|CaddyConfig|DockerConfig|Artifact|ArtifactMapping|DetectedProject|SharedPathRule|FrpServer|FrpClient|FrpProxy)\s+(?:struct\b|=)/gm
for (const file of walkFiles(path.join(modulesRoot, 'hostkit'), (name) => name.endsWith('.go'))) {
  for (const match of fs.readFileSync(file, 'utf8').matchAll(ownerTypes)) {
    fail(`${path.relative(repoRoot, file)} 不能在通用主机库声明业务类型 ${match[1]}`)
  }
}

// ---------------------------------------------------------------- 2. Go imports
console.log('==> 2. Go package import boundaries (go list)...')
const listed = execFileSync('go', ['list', '-e', '-f', '{{.ImportPath}}\t{{.Dir}}\t{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}', './modules/...'], {
  cwd: repoRoot,
  env: { ...process.env, GOWORK: 'off', GOFLAGS: '' },
  encoding: 'utf8',
  maxBuffer: 64 << 20,
})
// 生产代码、外部测试包和合成测试入口都要检查传递依赖。周报与检索只能通过公开插槽和消息访问业务来源。
const dependencyLines = execFileSync('go', ['list','-test','-f','{{.ImportPath}}\t{{join .Deps " "}}','./modules/...','./internal/weekly/...','./internal/search/...'],{
  cwd:repoRoot,env:{...process.env,GOWORK:'off',GOFLAGS:''},encoding:'utf8',maxBuffer:64<<20,
})
/** 输入 Go 编译包名，返回所属模块字符串。测试编译器添加的后缀不改变归属；基础库返回空。 */
function ownerOfImport(pkg) {
  if (/^dashbord\/internal\/weekly(?:_test|\.test)?(?:\s|\/|$)/.test(pkg)) return 'internal/weekly'
  if (/^dashbord\/internal\/search(?:_test|\.test)?(?:\s|\/|$)/.test(pkg)) return 'internal/search'
  return pkg.match(/^dashbord\/modules\/([a-z0-9_-]+?)(?:_test|\.test)?(?:\s|\/|$)/)?.[1]||''
}
for(const line of dependencyLines.split('\n')){
  const [pkg,items='']=line.split('\t'),from=ownerOfImport(pkg)
  if(!from)continue
  for(const item of items.split(' ')){
    const to=ownerOfImport(item)
    if(!to||to===from||SHARED_LIBS.has(to))continue
    fail(pkg+' 的传递依赖越界 '+item)
  }
}
const isStd = (imp) => !imp.split('/')[0].includes('.') && !imp.startsWith('dashbord/')
for (const line of listed.trim().split('\n')) {
  if (!line) continue
  const [pkg, dir, importsRaw] = line.split('\t')
  const parts = pkg.split('/')
  if (parts[0] !== 'dashbord' || parts[1] !== 'modules') continue
  const modA = parts[2]
  const isContract = parts[3] === 'contract'
  const imports = [...new Set((importsRaw || '').split(/\s+/).filter(Boolean))]
  for (const imp of imports) {
    if (isContract) {
      if (!isStd(imp) && !CONTRACT_ALLOWED_IMPORTS.has(imp)) fail(`${pkg} (contract) imports ${imp}: contracts import only the standard library and workbench/broker`)
      continue
    }
    if (!imp.startsWith('dashbord/')) continue
    const ip = imp.split('/')
    if (ip[1] !== 'modules') {
      fail(`${pkg} imports host package ${imp}: modules never import dashbord/internal, cmd or other host code`)
      continue
    }
    const modB = ip[2]
    if (modB === modA) continue
    if (STRICT_ZERO_CROSS_MODULE.has(modA) || STRICT_ZERO_CROSS_MODULE.has(modB)) {
      if (SHARED_LIBS.has(modB) && !SHARED_LIBS.has(modA)) continue
      fail(`${pkg} imports ${imp}: strict zero cross-module imports enforced for "${STRICT_ZERO_CROSS_MODULE.has(modA) ? modA : modB}" (use local consumer types and generic broker.Cap instead)`)
      continue
    }
    if (ip[3] === 'contract') continue
    if (SHARED_LIBS.has(modB) && !SHARED_LIBS.has(modA)) continue
    violation('go_imports', `${modA}->${modB}`, `${pkg} imports ${imp}: use dashbord/modules/${modB}/contract and the broker instead`)
  }
  if (isContract) {
    for (const fp of fs.readdirSync(dir).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))) {
      const src = fs.readFileSync(path.join(dir, fp), 'utf8').replace(/\/\/.*$/gm, '')
      const rel = path.relative(repoRoot, path.join(dir, fp))
      if (/\binterface\s*\{/.test(src)) fail(`${rel}: contract packages declare no interfaces`)
      for (const m of src.matchAll(/^func\s*\([^)]*\)\s*([A-Za-z_]\w*)/gm)) {
        if (m[1] !== 'Validate') fail(`${rel}: contract method ${m[1]} (only Validate is allowed)`)
      }
    }
  }
}

// ---------------------------------------------------------------- 3. tables
console.log('==> 3. Module SQL table ownership...')
function tableOwner(name) {
  const t = name.toLowerCase()
  if (HOST_TABLES.names.includes(t) || HOST_TABLES.prefixes.some((p) => t.startsWith(p))) return 'host'
  for (const id of moduleIds) {
    const legacy = LEGACY_TABLES[id] || { prefixes: [], names: [] }
    if (t === id || t.startsWith(`${id}_`) || legacy.names.includes(t) || legacy.prefixes.some((p) => t.startsWith(p))) return id
  }
  return null // not a known table name (an English word in a string, a CTE, sqlite_master …)
}
const SQL_TABLE = /\b(?:FROM|JOIN|INTO|UPDATE|TABLE(?:\s+IF\s+(?:NOT\s+)?EXISTS)?)\s+["`]?([A-Za-z_][A-Za-z0-9_]*)/gi
for (const id of moduleIds) {
  const files = walkFiles(path.join(modulesRoot, id), (f) => f.endsWith('.go') && !f.endsWith('_test.go'), new Set(['node_modules', 'dist', 'testdata', 'web']))
  for (const fp of files) {
    const src = fs.readFileSync(fp, 'utf8')
    const rel = path.relative(repoRoot, fp)
    for (const lit of src.match(/`[^`]*`|"(?:[^"\\\n]|\\.)*"/g) || []) {
      for (const m of lit.matchAll(SQL_TABLE)) {
        const owner = tableOwner(m[1])
        if (owner && owner !== id) {
          violation('tables', `${id}->${owner}:${m[1].toLowerCase()}`, `${rel} queries ${owner === 'host' ? 'host' : `module ${owner}`} table ${m[1]}: call a capability instead`)
        }
      }
    }
  }
}

// ---------------------------------------------------------------- 4. frontend
console.log('==> 4. Module frontend import boundaries...')
for (const id of moduleIds) {
  const webSrcDir = path.join(modulesRoot, id, 'web/src')
  const resolvedWebSrc = path.resolve(webSrcDir)
  // 测试和构建脚本允许复用通用工具，但不得借相对路径或动态加载引入其他业务模块。
  const moduleDir = path.join(modulesRoot, id)
  for (const fp of walkFiles(moduleDir, (f) => /\.[cm]?[jt]sx?$/.test(f))) {
    const inSource = fp.startsWith(resolvedWebSrc + path.sep)
    const src = fs.readFileSync(fp, 'utf8')
    const rel = path.relative(repoRoot, fp)
    const statements = [
      ...[...src.matchAll(/^\s*(import|export)\s+(type\s+)?[^;'"]*?from\s+['"]([^'"]+)['"]/gm)].map((m) => ({ spec: m[3], typeOnly: Boolean(m[2]) })),
      ...[...src.matchAll(/^\s*import\s+['"]([^'"]+)['"]/gm)].map((m) => ({ spec: m[1], typeOnly: false })),
      ...[...src.matchAll(/\b(?:import|require)\s*\(\s*['"`]([^'"`]+)['"`]\s*\)/g)].map((m) => ({ spec: m[1], typeOnly: false })),
    ]
    for (const { spec, typeOnly } of statements) {
      if (inSource && spec.includes('web/src/')) {
        fail(`${rel} references monolith web/src/* via "${spec}"`)
      } else if (spec.startsWith('.')) {
        const target = path.resolve(path.dirname(fp), spec)
        const owner = path.relative(modulesRoot, target).split(path.sep)[0]
        if (!inSource && owner !== id && moduleIds.includes(owner)) {
          fail(`${rel} imports another module through "${spec}"`)
        }
        if (inSource && target !== resolvedWebSrc && !target.startsWith(resolvedWebSrc + path.sep)) {
          fail(`${rel} has cross-boundary relative import "${spec}" escaping modules/${id}/web/src`)
        }
      } else if (spec.startsWith('@workbench-modules/')) {
        const [, modB, sub] = spec.match(/^@workbench-modules\/([^/]+)\/?(.*)$/) || []
        if (!modB || modB === id) continue
        if (STRICT_ZERO_CROSS_MODULE.has(id) || STRICT_ZERO_CROSS_MODULE.has(modB)) {
          fail(`${rel} imports ${spec}: strict zero cross-module imports enforced for "${STRICT_ZERO_CROSS_MODULE.has(id) ? id : modB}" (use local consumer types and ctx.capabilities / slots instead)`)
          continue
        }
        if (sub === 'contract' && typeOnly) continue
        violation('web_imports', `${rel} -> ${spec}`, `${rel} imports ${spec}: other modules are reached through ctx.capabilities / slots (type-only imports of @workbench-modules/${modB}/contract are allowed)`)
      }
    }
    if (inSource && id !== 'projects' && src.includes('/api/projects-hub')) {
      fail(`${rel} hardcodes monolith endpoint /api/projects-hub instead of CapabilityBroker`)
    }
  }
  const pkgJsonPath = path.join(modulesRoot, id, 'web/package.json')
  if (fs.existsSync(pkgJsonPath)) {
    const pkgJson = JSON.parse(fs.readFileSync(pkgJsonPath, 'utf8'))
    for (const sec of ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies']) {
      for (const [dep, version] of Object.entries(pkgJson[sec] || {})) {
        // 依赖名可通过 npm 别名或工作区路径改写，校验实际目标，不能只看键名。
        const named = dep.match(/^@workbench-modules\/([^/]+)$/)?.[1]
        const alias = version.match(/^(?:npm|workspace):@workbench-modules\/([^@/]+)/)?.[1]
        const local = version.match(/^(?:(?:file|link|workspace|portal):)?(\.{1,2}\/.*)$/)?.[1]
        const folder = local && path.relative(modulesRoot, path.resolve(path.dirname(pkgJsonPath), local)).split(path.sep)[0]
        for (const modB of new Set([named, alias, moduleIds.includes(folder) && folder])) {
          if (!modB || modB === id) continue
          if (STRICT_ZERO_CROSS_MODULE.has(id) || STRICT_ZERO_CROSS_MODULE.has(modB)) {
            fail(`modules/${id}/web/package.json (${sec}) depends on ${dep}: strict zero cross-module dependencies enforced for "${STRICT_ZERO_CROSS_MODULE.has(id) ? id : modB}"`)
          }
        }
      }
    }
  }
}

// ---------------------------------------------------------------- 5. frontend manifests
console.log('==> 5. Module frontend manifest declarations (web_declarations)...')
for (const id of moduleIds) {
  const setupPath = path.join(modulesRoot, id, 'web/src/setup.tsx')
  const manifestPath = path.join(modulesRoot, id, 'web/src/manifest.ts')
  if (fs.existsSync(setupPath) && !fs.existsSync(manifestPath)) {
    fail(`modules/${id}/web/src/setup.tsx exists without modules/${id}/web/src/manifest.ts`)
    continue
  }
  if (!fs.existsSync(manifestPath)) continue
  const mSrc = fs.readFileSync(manifestPath, 'utf8')
  const mRel = path.relative(repoRoot, manifestPath)
  // manifest.ts must be pure metadata (only `import type` allowed, zero runtime/React/component imports).
  for (const m of mSrc.matchAll(/^\s*import\s+(?!type\b)[^;\n]+/gm)) {
    fail(`${mRel} has runtime import "${m[0].trim()}": manifest.ts must stay pure metadata (only import type allowed)`)
  }
  const declaredIds = new Set([...mSrc.matchAll(/id:\s*['"]([^'"]+)['"]/g)].map((m) => m[1]))
  const webSrcDir = path.join(modulesRoot, id, 'web/src')
  for (const fp of walkFiles(webSrcDir, (f) => /\.(ts|tsx)$/.test(f) && !f.endsWith('manifest.ts'))) {
    const src = fs.readFileSync(fp, 'utf8')
    const rel = path.relative(repoRoot, fp)
    for (const m of src.matchAll(/\bcapabilities\.provide(?:<[^>]*>)?\(\s*['"]([^'"]+)['"]/g)) {
      if (!declaredIds.has(m[1])) fail(`${rel} provides frontend capability "${m[1]}" without declaring it in ${mRel}`)
    }
    for (const m of src.matchAll(/\bslots\.declareSlot\(\s*\{[^}]*id:\s*['"]([^'"]+)['"]/g)) {
      if (!declaredIds.has(m[1])) fail(`${rel} declares slot "${m[1]}" without declaring it in ${mRel}`)
    }
  }
}

// ---------------------------------------------------------------- baseline ratchet
let stale = 0
const pruned = {}
for (const section of Object.keys(seen)) {
  pruned[section] = []
  for (const key of baseline[section] || []) {
    if (seen[section].has(key)) pruned[section].push(key)
    else if (!pruneBaseline) {
      console.error(`  [FAIL] baseline entry no longer occurs (remove it or run --prune-baseline): [${section}: ${key}]`)
      stale++
    }
  }
}
if (pruneBaseline) {
  fs.writeFileSync(baselinePath, JSON.stringify({ ...baseline, ...pruned }, null, 2) + '\n')
  console.log(`baseline pruned: ${path.relative(repoRoot, baselinePath)}`)
}
const tolerated = Object.values(pruned).reduce((n, l) => n + l.length, 0)
if (violations + stale > 0) {
  console.error(`\nModule boundary check FAILED with ${violations} violation(s) and ${stale} stale baseline entr${stale === 1 ? 'y' : 'ies'}.`)
  process.exit(1)
}
console.log(`\nModule boundary check PASSED (${moduleIds.length} modules, single go.mod; ${tolerated} baselined legacy crossing(s) left to remove).`)
