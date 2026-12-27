#!/usr/bin/env node
// Generates per-module README.md (block-marked, preserving human-written sections outside markers)
// and docs/modules/OVERVIEW.md (global capability matrix, Mermaid dependency graph, host service map)
// from live backend Manifests (`go run ./cmd/dashbord --dump-module-meta`) and frontend `web/src/manifest.ts`.
//
// Usage:
//   node scripts/gen-module-docs.mjs          # generate / refresh all docs
//   node scripts/gen-module-docs.mjs --check  # fail with non-zero exit if any file is out of date

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const checkMode = process.argv.includes('--check')

const BEGIN_MARK = '<!-- BEGIN GENERATED:MODULE_MANIFEST -->'
const END_MARK = '<!-- END GENERATED:MODULE_MANIFEST -->'

const DIR_TO_MOD_ID = { localsvc: 'local' }
const MOD_ID_TO_DIR = { local: 'localsvc' }

const HOST_LABELS = {
  ai: 'AI 服务',
  'ai.asr': '语音转写（ASR）',
  tokens: 'API Token 验权',
  proxy: '出站代理路由',
  objstore: 'S3 对象存储',
  blob_channel: '加密同步文件通道',
  device_info: '本机设备标识',
  'net.private': '内网地址访问',
  exec: '本机命令执行',
  local_build: '本机构建',
}

async function loadFrontendManifest(modDir) {
  const fp = path.join(repoRoot, 'modules', modDir, 'web/src/manifest.ts')
  if (!fs.existsSync(fp)) return null
  // Pure-metadata manifest.ts only contains `import type` and a plain exported object:
  // Node 22.6+ natively executes type-stripped TS modules via dynamic import.
  const mod = await import(`${pathToFileURL(fp).href}?t=${Date.now()}`)
  for (const val of Object.values(mod)) {
    if (val && typeof val === 'object' && typeof val.id === 'string') return val
  }
  return null
}

function dumpBackendManifests() {
  const out = execFileSync('go', ['run', './cmd/dashbord', '--dump-module-meta'], {
    cwd: repoRoot,
    encoding: 'utf8',
    maxBuffer: 32 << 20,
  })
  const parsed = JSON.parse(out)
  return parsed.modules || []
}

function prefixOf(id) {
  const i = (id || '').indexOf('.')
  return i > 0 ? id.slice(0, i) : ''
}

function esc(s) {
  return String(s ?? '').replace(/\|/g, '\\|').replace(/\n/g, ' ')
}

function renderModuleGeneratedBlock(bm, fm) {
  const lines = []
  lines.push(BEGIN_MARK)
  lines.push('> 以下内容由 `scripts/gen-module-docs.mjs` 从 `manifest.go`、`web/src/manifest.ts` 及模块接口自动生成，请勿手工修改。')
  lines.push('')

  // Overview
  const sync = bm.surface?.sync
  const syncText = sync
    ? `\`${sync.module_id}\`（${sync.default_on ? '默认开启' : '默认关闭'}${sync.local_only ? '，本机专属' : ''}${sync.has_blobs ? '，含 Blob 通道' : ''}）`
    : '无（不同步）'
  lines.push('## 概览')
  lines.push(`- **模块 ID**：\`${bm.id}\` · **分组**：\`${bm.group || '-'}\` · **同步模块**：${syncText}`)
  if (bm.description) lines.push(`- **描述**：${bm.description}`)
  lines.push('')

  // Provides
  lines.push('## 对外提供（Provides）')
  const caps = bm.capabilities || []
  if (caps.length > 0) {
    lines.push('### 后端能力（Broker Capabilities）')
    lines.push('| 能力 ID | 标题 | 副作用 | 可见性 | 说明 |')
    lines.push('| --- | --- | --- | --- | --- |')
    for (const c of caps) {
      lines.push(`| \`${c.id}\` | ${esc(c.title)} | \`${c.effect || 'read'}\` | \`${c.visibility || 'public'}\` | ${esc(c.description || '-')} |`)
    }
    lines.push('')
  }

  const extPoints = bm.extension_points || []
  if (extPoints.length > 0) {
    lines.push('### 后端扩展点（Extension Points）')
    lines.push('| 扩展点 ID | 标题 | 说明 |')
    lines.push('| --- | --- | --- |')
    for (const ep of extPoints) {
      lines.push(`| \`${ep.id}\` | ${esc(ep.title)} | ${esc(ep.description || '-')} |`)
    }
    lines.push('')
  }

  const emits = bm.emits || []
  if (emits.length > 0) {
    lines.push('### 发出的事件（Emits）')
    lines.push('| 事件类型 | 标题 | 说明 |')
    lines.push('| --- | --- | --- |')
    for (const ev of emits) {
      lines.push(`| \`${ev.type}\` | ${esc(ev.title)} | ${esc(ev.description || '-')} |`)
    }
    lines.push('')
  }

  const fProvides = fm?.provides || []
  if (fProvides.length > 0) {
    lines.push('### 前端能力（Frontend Capabilities）')
    lines.push('| 能力 ID | 标题 | 说明 |')
    lines.push('| --- | --- | --- |')
    for (const c of fProvides) {
      lines.push(`| \`${c.id}\` | ${esc(c.title)} | ${esc(c.description || '-')} |`)
    }
    lines.push('')
  }

  const fSlots = fm?.slots || bm.slots || []
  if (fSlots.length > 0) {
    lines.push('### 开放前端插槽（Slots）')
    lines.push('| 插槽 ID | 类型 | 标题 | 说明 |')
    lines.push('| --- | --- | --- | --- |')
    for (const s of fSlots) {
      lines.push(`| \`${s.id}\` | \`${s.kind}\` | ${esc(s.title)} | ${esc(s.description || '-')} |`)
    }
    lines.push('')
  }

  if (caps.length === 0 && extPoints.length === 0 && emits.length === 0 && fProvides.length === 0 && fSlots.length === 0) {
    lines.push('_本模块当前无跨模块导出的能力、事件或插槽。_')
    lines.push('')
  }

  // Requires
  lines.push('## 外部依赖（Requires）')
  const consumes = [
    ...(bm.consumes || []).map((c) => ({ id: c.id, layer: 'backend', optional: c.optional !== false, degradation: c.degradation || '-' })),
    ...(fm?.consumes || []).map((c) => ({ id: c.id, layer: c.layer || 'frontend', optional: c.optional !== false, degradation: c.degradation || '-' })),
  ]
  if (consumes.length > 0) {
    lines.push('### 消费的跨模块能力（Consumes）')
    lines.push('| 能力 ID | 所属模块 | 层次 | 是否可选 | 降级说明 |')
    lines.push('| --- | --- | --- | --- | --- |')
    for (const c of consumes) {
      lines.push(`| \`${c.id}\` | \`${prefixOf(c.id) || '-'}\` | \`${c.layer}\` | ${c.optional ? '是' : '否'} | ${esc(c.degradation)} |`)
    }
    lines.push('')
  }

  const subs = bm.subscribes || []
  if (subs.length > 0) {
    lines.push('### 订阅的事件（Subscribes）')
    lines.push(subs.map((s) => `- \`${s}\``).join('\n'))
    lines.push('')
  }

  const extContribs = bm.contributes_extensions || []
  if (extContribs.length > 0) {
    lines.push('### 后端扩展点贡献（Contributes Extensions）')
    lines.push('| 目标扩展点 | 是否可选 | 说明 |')
    lines.push('| --- | --- | --- |')
    for (const ec of extContribs) {
      lines.push(`| \`${ec.point_id}\` | ${ec.optional ? '是' : '否'} | ${esc(ec.description || '-')} |`)
    }
    lines.push('')
  }

  const fContribs = fm?.contributes || []
  if (fContribs.length > 0) {
    lines.push('### 挂载的前端槽位贡献（Contributes）')
    lines.push('| 目标插槽 | 贡献 ID | 类型 | 标题 |')
    lines.push('| --- | --- | --- | --- |')
    for (const item of fContribs) {
      lines.push(`| \`${item.target}\` | \`${item.id}\` | \`${item.kind}\` | ${esc(item.title)} |`)
    }
    lines.push('')
  }

  const hostReqs = bm.requires_host || []
  if (hostReqs.length > 0) {
    lines.push('### 宿主平台服务依赖（RequiresHost）')
    lines.push('| 类别 | 名称 | 说明 | 是否可选 | 降级行为 |')
    lines.push('| --- | --- | --- | --- | --- |')
    for (const h of hostReqs) {
      lines.push(`| \`${h.kind}\` | \`${h.name}\` | ${HOST_LABELS[h.name] || h.name} | ${h.optional ? '是' : '否'} | ${esc(h.degradation || '-')} |`)
    }
    lines.push('')
  }

  if (consumes.length === 0 && subs.length === 0 && extContribs.length === 0 && fContribs.length === 0 && hostReqs.length === 0) {
    lines.push('_本模块无跨模块依赖或可选宿主服务依赖。_')
    lines.push('')
  }

  // Surface
  lines.push('## 模块能力面（自动采集）')
  const surf = bm.surface || {}
  lines.push(`- **HTTP 路由**：${surf.route_prefixes?.length ? `${surf.route_prefixes.map((p) => `\`/api${p}/*\``).join(', ')}（共 ${surf.route_count || 0} 条）` : '无'}`)
  lines.push(`- **首页块（HomeBlocks）**：${bm.home_blocks?.length ? bm.home_blocks.map((b) => `\`${b.id}\``).join(', ') : '无'}`)
  lines.push(`- **主库数据表**：${surf.main_tables?.length ? surf.main_tables.map((t) => `\`${t}\``).join(', ') : '无'}`)
  lines.push(`- **缓存库数据表**：${surf.cache_tables?.length ? surf.cache_tables.map((t) => `\`${t}\``).join(', ') : '无'}`)
  lines.push(END_MARK)
  return lines.join('\n')
}

function mergeWithExistingReadme(existing, title, id, generatedBlock) {
  if (!existing) {
    return `# ${title}（${id}）\n\n${generatedBlock}\n`
  }
  const start = existing.indexOf(BEGIN_MARK)
  const end = existing.indexOf(END_MARK)
  if (start !== -1 && end !== -1 && end > start) {
    return existing.slice(0, start) + generatedBlock + existing.slice(end + END_MARK.length)
  }
  const trimmed = existing.trimEnd()
  return `${trimmed}\n\n${generatedBlock}\n`
}

function renderOverview(entries) {
  const lines = []
  lines.push('<!-- Code generated by scripts/gen-module-docs.mjs; DO NOT EDIT. -->')
  lines.push('# Dashbord 业务模块契约全景总览')
  lines.push('')
  lines.push('> 本文档由 `scripts/gen-module-docs.mjs` 从各模块 `manifest.go`、`web/src/manifest.ts` 及运行态自省接口自动生成。')
  lines.push('')
  lines.push('## 1. 模块能力面汇总矩阵')
  lines.push('')
  lines.push('| 模块 | 标题 | 后端能力 | 前端能力 | 开放插槽 | 消费能力 | 宿主依赖 | 路由数 | 首页块 | 多端同步 | 详情 |')
  lines.push('| --- | --- | ---: | ---: | ---: | ---: | --- | ---: | ---: | --- | --- |')

  const knownIds = new Set(entries.map((e) => e.bm.id))
  const edges = new Set()
  const hostMap = new Map()

  for (const { dirName, bm, fm } of entries) {
    const bCaps = (bm.capabilities || []).length
    const fCaps = (fm?.provides || []).length
    const slots = (fm?.slots || bm.slots || []).length
    const consumes = (bm.consumes || []).length + (fm?.consumes || []).length
    const hostList = (bm.requires_host || []).map((h) => `\`${h.name}\``).join(', ') || '-'
    const routes = bm.surface?.route_count || 0
    const homes = (bm.home_blocks || []).length
    const sync = bm.surface?.sync ? `\`${bm.surface.sync.module_id}\`` : '-'
    lines.push(`| \`${bm.id}\` | ${esc(bm.title)} | ${bCaps} | ${fCaps} | ${slots} | ${consumes} | ${hostList} | ${routes} | ${homes} | ${sync} | [README](../../modules/${dirName}/README.md) |`)

    for (const h of bm.requires_host || []) {
      const k = `${h.kind}:${h.name}`
      if (!hostMap.has(k)) hostMap.set(k, [])
      hostMap.get(k).push({ id: bm.id, title: bm.title, optional: h.optional, degradation: h.degradation })
    }
    const deps = new Set()
    for (const c of bm.consumes || []) deps.add(prefixOf(c.id))
    for (const s of bm.subscribes || []) deps.add(prefixOf(s))
    for (const c of fm?.consumes || []) deps.add(prefixOf(c.id))
    for (const c of fm?.contributes || []) deps.add(prefixOf(c.target))
    for (const d of deps) {
      if (d && d !== bm.id && knownIds.has(d)) edges.add(`${bm.id} -.-> ${d}`)
    }
  }

  lines.push('')
  lines.push('## 2. 跨模块依赖拓扑图')
  lines.push('')
  lines.push('```mermaid')
  lines.push('flowchart LR')
  for (const { bm } of entries) {
    lines.push(`  ${bm.id}["${bm.title} (${bm.id})"]`)
  }
  for (const edge of Array.from(edges).sort()) {
    lines.push(`  ${edge}`)
  }
  lines.push('```')
  lines.push('')
  lines.push('## 3. 宿主平台服务依赖反查表')
  lines.push('')
  if (hostMap.size === 0) {
    lines.push('_尚无模块声明 `RequiresHost`（将在 Phase 2/3 迁移中逐步补齐）。_')
  } else {
    lines.push('| 类别 | 服务/能力 | 说明 | 依赖模块 |')
    lines.push('| --- | --- | --- | --- |')
    for (const k of Array.from(hostMap.keys()).sort()) {
      const [kind, name] = k.split(':')
      const mods = hostMap.get(k).map((m) => `\`${m.id}\`${m.optional ? '（可选）' : ''}`).join(', ')
      lines.push(`| \`${kind}\` | \`${name}\` | ${HOST_LABELS[name] || name} | ${mods} |`)
    }
  }
  lines.push('')
  return lines.join('\n')
}

async function main() {
  const modulesRoot = path.join(repoRoot, 'modules')
  const modDirs = fs.readdirSync(modulesRoot, { withFileTypes: true })
    .filter((e) => e.isDirectory() && e.name !== 'hostkit')
    .map((e) => e.name)
    .sort()

  const backendList = dumpBackendManifests()
  const byId = new Map(backendList.map((m) => [m.id, m]))

  const entries = []
  for (const dirName of modDirs) {
    const id = DIR_TO_MOD_ID[dirName] || dirName
    const bm = byId.get(id)
    if (!bm) continue
    const fm = await loadFrontendManifest(dirName)
    entries.push({ dirName, bm, fm })
  }

  const outOfDate = []
  for (const { dirName, bm, fm } of entries) {
    const readmePath = path.join(modulesRoot, dirName, 'README.md')
    const existing = fs.existsSync(readmePath) ? fs.readFileSync(readmePath, 'utf8') : ''
    const block = renderModuleGeneratedBlock(bm, fm)
    const next = mergeWithExistingReadme(existing, bm.title || bm.id, bm.id, block)
    if (next !== existing) {
      if (checkMode) outOfDate.push(path.relative(repoRoot, readmePath))
      else fs.writeFileSync(readmePath, next, 'utf8')
    }
  }

  const overviewPath = path.join(repoRoot, 'docs/modules/OVERVIEW.md')
  const existingOverview = fs.existsSync(overviewPath) ? fs.readFileSync(overviewPath, 'utf8') : ''
  const nextOverview = renderOverview(entries)
  if (nextOverview !== existingOverview) {
    if (checkMode) outOfDate.push(path.relative(repoRoot, overviewPath))
    else {
      fs.mkdirSync(path.dirname(overviewPath), { recursive: true })
      fs.writeFileSync(overviewPath, nextOverview, 'utf8')
    }
  }

  if (checkMode) {
    if (outOfDate.length > 0) {
      console.error(`Module docs are out of date (${outOfDate.length} files). Run \`node scripts/gen-module-docs.mjs\`:\n  - ${outOfDate.join('\n  - ')}`)
      process.exit(1)
    }
    console.log(`Module docs check PASSED (${entries.length} modules + OVERVIEW.md up to date).`)
  } else {
    console.log(`Generated module docs for ${entries.length} modules + docs/modules/OVERVIEW.md.`)
  }
}

main().catch((err) => {
  console.error(err)
  process.exit(1)
})
