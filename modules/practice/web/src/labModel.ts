/** 实验室只保存用户明确选择的文件集。以下类型描述学习模块自己的协议，运行过程和本机令牌不能写入历史版本。 */
import { guides, type Pattern } from './algorithmTrace'

import { additionalLanguages, extendedStarters, extendedTests, sumHeader } from './labExtensions'

export const languages = {
  go: { name: 'Go', entry: 'main.go', test: 'main_test.go', words: 'func package import fmt.Println fmt.Scan return range append make int string len for if else' },
  python: { name: 'Python', entry: 'main.py', test: 'test_main.py', words: 'def input print import return range enumerate split map int list for if else elif in' },
  javascript: { name: 'JavaScript', entry: 'main.js', test: 'test_main.js', words: 'const let function return console.log require process.stdin String Number split map reduce for if else' },
  typescript: { name: 'TypeScript', entry: 'main.ts', test: 'test_main.ts', words: 'const let function return console.log import type interface string number boolean split map reduce for if else' },
  ...additionalLanguages,
}
export type Language = keyof typeof languages
export type Source = { title: string; task: string; language: Language; files: { name: string; text: string }[]; cases: { name: string; input: string; expected: string; check: boolean }[] }
export type Evidence = { digest: string; runner: string; status: string; passed: number; total: number; at: number }
// 实战与课程分开保存，历史只持有关联标识，不保留外部任务正文、运行日志或读取权限。
export type CacheWork = { version: 1; stage: number; mode: '教程' | '挑战' | '独立'; reflection?: string; target?: string }
export type Revision = { work?: CacheWork; id: string; project: string; parents?: string[]; seq: number; at: number; source: Source; notes?: string; evidence?: Evidence }
export type History = { accepted?: string[]; rows: Revision[] | null; heads: string[] | null; missing: boolean }
export type Directory = { scope: string; items?: { stage?: number | null; title: string; project: string; at: number; language: Language; count: number }[] | null; tools: { language: Language; image: string; version?: string; reason?: string }[] }
export type Log = { Status: string; Out: string; Err: string; Millis: number }
export type Result = { token?: string; evidence: Evidence; cases?: Log[]; build: Log; unit?: Log; peak_kib: number }
export const labels: Record<string, string> = { passed: '所选用例通过', observed: '仅观察输出', failed: '输出不符', compile: '构建失败', runtime: '运行异常', limit: '超出限制', stopped: '已停止', built: '构建成功' }

/** starter 接收语言编号，为新建实验返回可修改的独立示例。只生成文本，客户端不会执行源码。 */
export function starter(language: Language): Source {
  const code = {
    ...extendedStarters,
    go: 'package main\n\nimport "fmt"\n\n// main 从标准输入读取两个整数并输出和，输入无效时直接结束。\nfunc main() {\n\tvar a, b int\n\tif _, err := fmt.Scan(&a, &b); err != nil { return }\n\tfmt.Println(a + b)\n}\n',
    python: '# 从首行读取两个整数，输出它们的和。\na, b = map(int, input().split())\nprint(a + b)\n',
    javascript: "// 读取一组以空格分隔的整数，输出两数之和。\nconst fs = require('node:fs')\nconst [a, b] = fs.readFileSync(0, 'utf8').trim().split(/\\s+/).map(Number)\nconsole.log(a + b)\n",
    typescript: "// 使用可擦除的类型注解声明输入，输出两个整数之和。\nimport { readFileSync } from 'node:fs'\nconst values: number[] = readFileSync(0, 'utf8').trim().split(/\\s+/).map(Number)\nconsole.log(values[0] + values[1])\n",
  }
  // C++ 的主程序与单测必须分别拥有入口，公共实现写进头文件防止重复定义 main。
  const files:Source['files']=[{ name: languages[language].entry, text: code[language] }]
  if(language==='cpp')files.push({name:'sum.hpp',text:sumHeader})
  return { title: '整数相加', language, task: '从标准输入读取两个以空格分隔的整数，将和写入标准输出。', files,
    cases: [{ name: '正数', input: '2 3\n', expected: '5', check: true }, { name: '含负数', input: '-7 4\n', expected: '-3', check: true }] }
}

/** testFile 接收语言编号，返回本机单元测试发现规则及示例。示例只验证基础断言，用户需要替换为自己的模块调用。 */
export function testFile(language: Language) {
  const samples = {
    ...extendedTests,
    go: 'package main\n\nimport "testing"\n\n// TestAddition 接收测试上下文，无返回值。请把表达式替换为被测函数，结果不符时报告失败。\nfunc TestAddition(t *testing.T) {\n\tif 2 + 3 != 5 { t.Fatal("求和错误") }\n}\n',
    python: 'import unittest\n\n# 请将求和表达式替换为实际模块的调用。\nclass Addition(unittest.TestCase):\n    # 检查基本样例，断言失败时报告差异。\n    def test_sum(self):\n        self.assertEqual(2 + 3, 5)\n',
    javascript: "const test = require('node:test')\nconst assert = require('node:assert/strict')\n// 请将求和表达式替换为实际模块的调用。\ntest('基本样例', () => assert.equal(2 + 3, 5))\n",
    typescript: "import test from 'node:test'\nimport assert from 'node:assert/strict'\n// 请将求和表达式替换为实际模块的调用。\ntest('基本样例', () => assert.equal(2 + 3, 5))\n",
  }
  return { name: languages[language].test, text: samples[language] }
}

/** exercise 接收内置专题编号，返回独立的标准输入输出练习。只使用已经公开的教学样例，不读取个人演算、未开卷题或参考实现。 */
export function exercise(pattern: Pattern): Source {
  const guide = guides[pattern]
  // 各组分别覆盖基础场景和容易遗漏的边界。输出严格约定为单行文本，与回放页的解释文案分离。
  const tasks: Record<Pattern, [string, string, string, string]> = {
    dp: ['输出最大收益。', '14', '-5 -2 -3', '0'],
    binary: ['输出从 0 开始的下标，找不到输出数组长度。', '1', '1 2 3\n4', '3'],
    window: ['输出窗口最大和。', '-5', '5 -6 7\n3', '6'],
    sort: ['输出升序整数，以单个空格分隔。', '1 2 2 4 5', '2 -1 2', '-1 2 2'],
    list: ['输出后中点的节点值。', '3', '7 2 8 3', '8'],
    tree: ['输出最大路径和。', '12', '5 -8', '-3'],
    bfs: ['输出最少边数，不可达时输出 -1。', '3', '0>1 1>0\n3', '-1'],
  }
  const [output, expected, edge, answer] = tasks[pattern]
  const first = pattern === 'bfs' ? '第一行以空格分隔 u>v 形式的有向边。' : '第一行是空格分隔的整数。'
  const second = guide.param ? '第二行为' + guide.param + '。' : ''
  return {
    title: guide.title + ' · 专题实现', task: guide.signal + '\n' + first + second + output + '\n' + guide.boundary,
    language: 'go', files: [{ name: 'main.go', text: '' }],
    cases: [
      { name: '教学样例', input: guide.base + (guide.param ? '\n' + guide.initial : '') + '\n', expected, check: true },
      { name: '边界条件', input: edge + '\n', expected: answer, check: true },
    ],
  }
}
