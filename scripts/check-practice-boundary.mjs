#!/usr/bin/env node
// 将旧版金样写入一次性空仓库，调用实际边界检查器。测试不读取、构建或依赖任何真实业务提供方。
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'

const { boundaries } = JSON.parse(readFileSync(new URL('../modules/practice/testdata/legacy/baseline.json', import.meta.url), 'utf8'))
const root = mkdtempSync(join(tmpdir(), 'practice-boundary-'))
const checker = join(root, 'scripts/check-kernel-boundary.mjs')

/** write 接收临时相对路径 file 和 UTF-8 内容 body（字符串），无返回值。创建目录或写入失败时终止。 */
function write(file, body) {
  const dest = join(root, file)
  assert.ok(dest.startsWith(root + '/'))
  mkdirSync(dirname(dest), { recursive: true })
  writeFileSync(dest, body)
}

/** scan 无参数，返回检查进程的退出状态和诊断。超时与命令执行失败不能当成发现越界。 */
function scan() {
  const result = spawnSync(process.execPath, [checker], { cwd: root, encoding: 'utf8', timeout: 60000 })
  if (result.error) throw result.error
  return result
}

try {
  mkdirSync(dirname(checker))
  copyFileSync(new URL('./check-kernel-boundary.mjs', import.meta.url), checker)
  write('go.mod', 'module dashbord\n\ngo 1.22\n')
  // 只提供空包使 Go 能够解析虚构测试依赖。先验证干净样本通过，避免将扫描器自身故障识别为拒绝。
  for (const folder of ['internal/weekly', 'internal/search', 'modules/collect/contract', 'modules/practice']) {
    write(folder + '/empty.go', 'package sample\n')
  }
  write('modules/practice/web/src/self.ts', 'export type Key = string\n')
  const clean = scan()
  assert.equal(clean.status, 0, clean.stderr)
  for (const {file, source} of boundaries) {
    write('modules/practice/' + file, (file.endsWith('.go') ? 'package sample\n' : '') + source + '\n')
  }
  // 反向引用与相对路径独立验证，避免只对学习发起的依赖生效。
  write('modules/books/web/src/reverse.ts', "export type { Key } from '@workbench-modules/practice'\n")
  write('modules/practice/web/src/relative.ts', "import '../../../books/web/src/reverse'\n")
  const result = scan()
  assert.equal(result.status, 1, result.stderr)
  for (const {file, allowed} of boundaries) {
    const expected = file.endsWith('.go') ? 'dashbord/modules/practice imports dashbord/modules/collect/contract' : 'modules/practice/' + file
    assert.equal(result.stderr.includes(expected), !allowed, file + '\n' + result.stderr)
  }
  assert.match(result.stderr, /modules\/books\/web\/src\/reverse\.ts/)
  assert.match(result.stderr, /modules\/practice\/web\/src\/relative\.ts/)
  console.log('学习边界通过正例及类型、生成转导、动态加载、测试、清单、反向与相对引用反例')
} finally {
  rmSync(root, { recursive: true, force: true })
}
