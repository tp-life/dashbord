#!/usr/bin/env node
// Plan traceability check for the plugin system.
//
//   node scripts/plan-check.mjs          static e2e check (names exist) + runs the mapped Go tests
//   node scripts/plan-check.mjs --e2e    also runs scripts/e2e-plugins.mjs and requires each mapped check to PASS
//
// Fails when: a §1–§8 heading of the plan has no requirement in docs/plans/plugin-plan-coverage.json;
// a requirement has no Go test or e2e check; a mapped Go test is missing or fails; a mapped e2e check
// is missing (or, with --e2e, does not pass); a mapped file is missing.

import { spawnSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

const root = new URL('..', import.meta.url).pathname
const cov = JSON.parse(readFileSync(join(root, 'docs/plans/plugin-plan-coverage.json'), 'utf8'))
const plan = readFileSync(join(root, cov.plan), 'utf8')
const e2eSrc = readFileSync(join(root, 'scripts/e2e-plugins.mjs'), 'utf8')
const runE2E = process.argv.includes('--e2e')
const problems = []

// 1. Every plan section §1–§8 (## N. / ### N.M) is covered by at least one requirement.
const sections = [...plan.matchAll(/^#{2,3} (\d+(?:\.\d+)?)\.? /gm)].map((m) => m[1]).filter((s) => Number(s.split('.')[0]) <= 8)
const bySection = new Map()
for (const r of cov.requirements) bySection.set(r.section, [...(bySection.get(r.section) || []), r])
// A heading with only subsections (e.g. "## 3." above 3.1–3.3) is covered through them.
const covered = (s) => bySection.has(s) || [...bySection.keys()].some((k) => k.startsWith(s + '.'))
for (const s of sections) if (!covered(s)) problems.push(`plan §${s} has no requirement in the coverage map`)
for (const s of bySection.keys()) if (!sections.includes(s)) problems.push(`coverage map names §${s}, which is not a plan section`)

// 2. Every requirement has at least one executable check; files exist.
// "workbench/..." files live in the kernel checkout (WORKBENCH_DIR, default a sibling ../workbench clone).
const filePath = (f) =>
  f.startsWith('workbench/') ? join(process.env.WORKBENCH_DIR || join(root, '..', 'workbench'), f.slice('workbench/'.length)) : join(root, f)
for (const r of cov.requirements) {
  if (!(r.go?.length || r.e2e?.length)) problems.push(`§${r.section} "${r.req}" has no Go test or e2e check`)
  for (const f of r.files || []) if (!existsSync(filePath(f))) problems.push(`§${r.section} missing file ${f}`)
}

// 3. Go tests: exist in their package, then run once per package.
const goByPkg = new Map()
for (const r of cov.requirements)
  for (const ref of r.go || []) {
    const i = ref.lastIndexOf('/')
    const pkg = ref.slice(0, i)
    const name = ref.slice(i + 1)
    goByPkg.set(pkg, new Set([...(goByPkg.get(pkg) || []), name]))
  }
// Packages are flagship paths ("internal/x"), nested flagship modules ("modules/notes") or kernel
// packages ("workbench/extensions/plugins", run from the resolved github.com/tp-life/workbench).
const importPath = (pkg) =>
  pkg.startsWith('workbench/') ? `github.com/tp-life/${pkg}` : pkg.startsWith('modules/') ? `github.com/tp-life/dashbord/${pkg}` : `./${pkg}`
const pkgDir = (pkg) => {
  if (!importPath(pkg).startsWith('github.com/')) return join(root, pkg)
  const r = spawnSync('go', ['list', '-f', '{{.Dir}}', importPath(pkg)], { cwd: root, encoding: 'utf8' })
  return r.status === 0 ? r.stdout.trim() : ''
}
const goResult = new Map()
for (const [pkg, names] of goByPkg) {
  const dir = pkgDir(pkg)
  const src = dir && existsSync(dir) ? readdirSync(dir).filter((f) => f.endsWith('_test.go')).map((f) => readFileSync(join(dir, f), 'utf8')).join('\n') : ''
  const present = [...names].filter((n) => new RegExp(`^func ${n}\\(t \\*testing\\.T\\)`, 'm').test(src))
  for (const n of names) if (!present.includes(n)) problems.push(`Go test ${pkg}/${n} does not exist`)
  if (!present.length) continue
  const run = spawnSync('go', ['test', importPath(pkg), '-count=1', '-json', '-run', `^(${present.join('|')})$`], { cwd: root, encoding: 'utf8', maxBuffer: 64 << 20 })
  for (const line of run.stdout.split('\n')) {
    if (!line.startsWith('{')) continue
    const ev = JSON.parse(line)
    if (ev.Test && !ev.Test.includes('/') && (ev.Action === 'pass' || ev.Action === 'fail')) goResult.set(`${pkg}/${ev.Test}`, ev.Action)
  }
  for (const n of present) if (goResult.get(`${pkg}/${n}`) !== 'pass') problems.push(`Go test ${pkg}/${n} ${goResult.get(`${pkg}/${n}`) || 'did not run'}`)
}

// 4. e2e checks: names exist in the suite (templated width checks via the width list); with --e2e, PASS.
const widths = (e2eSrc.match(/for \(const width of \[([\d,\s]+)\]\)/)?.[1] || '').split(',').map((s) => s.trim())
const staticName = (n) => {
  const w = n.match(/^(\d+)px: (overlay drawer|inline)$/)
  if (w) return widths.includes(w[1]) && (w[2] === 'overlay drawer') === Number(w[1]) < 1024
  return e2eSrc.includes(`'${n}'`) || e2eSrc.includes(`\`${n}\``)
}
let passed = null
if (runE2E) {
  console.log('running scripts/e2e-plugins.mjs …')
  const out = spawnSync('node', ['scripts/e2e-plugins.mjs'], { cwd: root, encoding: 'utf8', maxBuffer: 64 << 20 }).stdout
  passed = out.split('\n').filter((l) => l.startsWith('PASS')).map((l) => l.replace(/^PASS\s+\[[^\]]+\]\s+/, ''))
}
for (const r of cov.requirements)
  for (const n of r.e2e || []) {
    if (!staticName(n)) problems.push(`e2e check "${n}" not found in scripts/e2e-plugins.mjs`)
    else if (passed && !passed.some((p) => p.startsWith(n))) problems.push(`e2e check "${n}" did not pass`)
  }

// Report.
const rows = sections.map((s) => {
  const reqs = bySection.get(s) || []
  const go = reqs.flatMap((r) => r.go || []).length
  const e2e = reqs.flatMap((r) => r.e2e || []).length
  return `  §${s.padEnd(4)} ${String(reqs.length).padStart(2)} requirements  ${String(go).padStart(2)} Go  ${String(e2e).padStart(2)} e2e`
})
console.log(`plan sections §1–§8: ${sections.length}, requirements: ${cov.requirements.length}, Go tests: ${goResult.size} run, e2e: ${runE2E ? 'run' : 'names checked'}`)
console.log(rows.join('\n'))
if (problems.length) {
  console.log(`\n${problems.length} problem(s):`)
  for (const p of problems) console.log('  ✗ ' + p)
  process.exit(1)
}
console.log('\nOK: every plan section is mapped, every requirement has passing tests.')
