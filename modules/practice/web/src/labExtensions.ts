/** 扩展语言只提供可编辑的文本示例和文件约定。解释器、工具链版本、隔离策略和可执行参数全部由本机服务核对。 */
export const additionalLanguages = {
  java: { name: 'Java', entry: 'Main.java', test: 'TestMain.java', words: 'class public static void main String int long System.out.println java.util.Scanner import return new if else for while' },
  cpp: { name: 'C++', entry: 'main.cpp', test: 'test_main.cpp', words: 'include namespace vector string std::cin std::cout long int auto const return for while if else' },
  rust: { name: 'Rust', entry: 'main.rs', test: 'test_main.rs', words: 'fn pub use mod let mut match impl struct String Vec Option Result println unwrap split_whitespace parse return if else for' },
  sql: { name: 'SQL', entry: 'main.sql', test: 'test_main.sql', words: 'SELECT FROM WHERE ORDER BY GROUP HAVING LIMIT AS JOIN INNER LEFT ON COUNT SUM AVG CAST INTEGER TEXT WITH CASE WHEN THEN ELSE END lab_input lab_lines lab_result line_no column_no value' },
  shell: { name: 'Shell', entry: 'main.sh', test: 'test_main.sh', words: 'read printf echo if then else fi for in do done while case esac local source function return exit set' },
}

/** 语言提示与文件名约束一同展示。用户切换语言后原用例仍然保留，说明输入转换和断言规则以免误用旧题。 */
export const runnerNotes = {
  go: 'Go 单测文件以 _test.go 结尾，构建不下载外部依赖。',
  python: 'Python 3 用 unittest 发现 test_ 开头的文件。',
  javascript: '使用 Node 内置测试器，测试文件以 test_ 开头。',
  typescript: '使用 Node 内置测试器，测试文件以 test_ 开头。只支持可擦除类型语法，不做静态类型检查。',
  java: 'Java 21 使用默认包的 Main 类。Test 开头的文件各提供同名测试类和 main 方法，执行时启用断言。堆内存上限 256 MiB。',
  cpp: 'C++20 可添加 .h 或 .hpp 头文件。test_ 开头的 .cpp 各自提供 main，与除 main.cpp 外的公共实现一起编译。',
  rust: 'Rust 2021 使用 mod 引入辅助文件。每份 test_ 开头的 .rs 单独编译为测试程序，不加载 Cargo 依赖。',
  sql: '每组输入新建 SQLite 内存库。lab_lines(line_no, text) 保存原始行，lab_input(line_no, column_no, value) 按空白分列，行列从 1 开始。辅助文件按顺序建表，main.sql 写一条查询。按制表符分列，空值显示 NULL。test_ 开头的查询用第一组输入检查 lab_result，只返回数值 1 表示通过。',
  shell: 'Bash 不加载登录配置。辅助脚本可用 source 引入，test_ 开头的脚本依次独立执行，非零退出表示失败。',
}

export const extendedStarters = {
  java: `import java.util.Scanner;

// 整数加法示例，输入和输出均限于当前用例。
public class Main {
    // 接收两个长整数，返回其和。示例约定结果在 long 范围内。
    static long add(long a, long b) { return a + b; }

    // 不使用命令行参数，无返回值。标准输入缺少整数时结束。
    public static void main(String[] args) {
        Scanner input = new Scanner(System.in);
        if (!input.hasNextLong()) return;
        long a = input.nextLong();
        if (input.hasNextLong()) System.out.println(add(a, input.nextLong()));
    }
}
`,
  cpp: `#include <iostream>
#include "sum.hpp"

// 从标准输入读取两个整数，输出求和结果。读取失败时返回非零状态。
int main() {
    long long a, b;
    if (!(std::cin >> a >> b)) return 1;
    std::cout << add(a, b) << '\\n';
    return 0;
}
`,
  rust: `use std::io::{self, Read};

// 接收两个整数，返回它们的和。样例约定结果在 i64 范围内。
pub fn add(a: i64, b: i64) -> i64 { a + b }

// 无命令行参数，读取标准输入并输出结果。读取错误交给运行器，缺少整数时不输出。
fn main() -> io::Result<()> {
    let mut line = String::new();
    io::stdin().read_to_string(&mut line)?;
    let mut numbers = line.split_whitespace().map(str::parse::<i64>);
    if let (Some(Ok(a)), Some(Ok(b))) = (numbers.next(), numbers.next()) {
        println!("{}", add(a, b));
    }
    Ok(())
}
`,
  sql: `-- 单独读取第一行的两个文本字段。每组用例独占内存库，不访问业务数据。
SELECT SUM(CAST(value AS INTEGER)) AS total
FROM lab_input
WHERE line_no = 1 AND column_no <= 2;
`,
  shell: `# 标准输入按十进制处理，先检查字面量，避免把输入作为算术表达式解释。
read -r a b || [[ -n "$b" ]] || exit 1
[[ $a =~ ^-?[0-9]+$ && $b =~ ^-?[0-9]+$ ]] || exit 1
x=$((10#\${a#-}))
y=$((10#\${b#-}))
if [[ $a == -* ]]; then x=$((-x)); fi
if [[ $b == -* ]]; then y=$((-y)); fi
printf '%s\\n' "$((x + y))"
`,
}

export const sumHeader = `#pragma once
// 两个有符号整数相加，返回其和。调用方应确保结果在 long long 范围内。
inline long long add(long long a, long long b) { return a + b; }
`

export const extendedTests = {
  java: `// 测试主类的求和方法，使用运行器启用的断言。
public class TestMain {
    // 无需命令行参数，无返回值。结果不符时抛出断言错误。
    public static void main(String[] args) {
        assert Main.add(-7, 4) == -3 : "负数求和失败";
    }
}
`,
  cpp: `#include <cassert>
#include "sum.hpp"

// 无参数，正确时返回零，失败时通过断言终止测试。
int main() {
    assert(add(-7, 4) == -3);
    return 0;
}
`,
  rust: `// 以模块形式引入主文件，只检查公开的求和函数。
#[path = "main.rs"]
mod solution;

// 无参数、无返回值。断言失败时由测试程序报告差异。
#[test]
fn negative_input() {
    assert_eq!(solution::add(-7, 4), -3);
}
`,
  sql: `-- 断言第一组用例只返回一行且和为 5。改题时按实际输出列修改。
SELECT COUNT(*) = 1 AND MIN(total) = 5 FROM lab_result;
`,
  shell: `# 在同一隔离容器内用负数测试入口，输出错误或进程失败时退出。
actual=$(printf '%s\\n' '-7 4' | /bin/bash main.sh) || exit 1
[[ $actual == -3 ]] || exit 1
`,
}
