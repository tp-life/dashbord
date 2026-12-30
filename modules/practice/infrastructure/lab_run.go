// 实验室使用按语言登记的工具链。只允许预定义的构建、单测和标准输入输出任务，代码与测试内容都留在一次性容器中。
package infrastructure

import (
	"context"
	"dashbord/modules/practice/domain"
	"errors"
	"strings"
	"time"
)

// LabResult 是本次请求可读的过程记录。仅 Evidence 用于签发保存凭据，编译输出和用例日志不进入同步或备份。
type LabResult struct {
	Evidence domain.LabEvidence `json:"evidence"`
	Build    LabOutput          `json:"build"`
	Unit     *LabOutput         `json:"unit,omitempty"`
	Cases    []LabOutput        `json:"cases"`
	Peak     int64              `json:"peak_kib"`
	Token    string             `json:"token,omitempty"`
}

// basicCommands 接收已核对的源码与文件名，返回构建、运行与可选单元测试参数。没有测试文件时不虚构单测成绩。
func basicCommands(src domain.LabSource) (build, run, tests []string) {
	switch src.Language {
	case "go":
		build = []string{"go", "build", "-trimpath", "-o", "/tmp/program", "."}
		run = []string{"/tmp/program"}
	case "python":
		build = []string{"python3", "-m", "py_compile"}
		run = []string{"python3", "main.py"}
	case "javascript":
		build = []string{"/bin/sh", "-c", `set -e; for f do node --check "$f"; done`, "check"}
		run = []string{"node", domain.LabEntry(src.Language)}
	case "typescript":
		// Node 24 运行 .ts 时能擦除类型，但 --check 会直接按 JavaScript 解析。先用同版本的
		// 内置解析器剥离类型，再检查临时副本的语法。构建不导入或执行用户模块，也不承诺静态类型检查。
		// 文件名只用作位置参数，逐个检查包括单测在内的文件。临时副本位于容器内，检查后即移除。
		build = []string{"/bin/sh", "-ec", `for f do
  node --disable-warning=ExperimentalWarning -e '
    const text = require("node:fs").readFileSync(process.argv[1], "utf8")
    process.stdout.write(require("node:module").stripTypeScriptTypes(text))
  ' "$f" > /tmp/check.js && node --check /tmp/check.js || { echo "语法预检失败 $f" >&2; exit 1; }
done
rm /tmp/check.js`, "check"}
		run = []string{"node", domain.LabEntry(src.Language)}
	}
	for _, f := range src.Files {
		if src.Language != "go" {
			build = append(build, f.Name)
		}
		if src.Language == "go" && strings.HasSuffix(f.Name, "_test.go") {
			tests = []string{"go", "test", "-trimpath", "-count=1", "-timeout=5s", "."}
		}
		if strings.HasPrefix(f.Name, "test_") {
			switch src.Language {
			case "python":
				tests = []string{"python3", "-m", "unittest", "discover", "-p", "test_*.py"}
			case "javascript", "typescript":
				if tests == nil {
					tests = []string{"node", "--test", "--test-concurrency=1"}
				}
				tests = append(tests, f.Name)
			}
		}
	}
	return
}

// RunLab 接收上下文、经过确认的源码、预览的运行器版本与仅构建标记，返回本机输出或环境错误。
// 运行前重新核对镜像。所有退出路径关闭整份容器，取消/超限后不得再启动下一用例。
func RunLab(ctx context.Context, src domain.LabSource, version string, buildOnly bool) (LabResult, error) {
	var r LabResult
	if err := src.Validate(); err != nil {
		return r, err
	}
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	// 在创建容器之前拒绝缺少完整执行协议的语言。未知输入绝不落到默认解释器。
	tool, ok := findToolchain(src.Language)
	if !ok {
		return r, errors.New("当前版本不支持该语言")
	}
	build, run, tests := tool.commands(src)
	if len(build) == 0 || len(run) == 0 {
		return r, errors.New("运行器缺少构建或执行入口")
	}
	box, err := OpenLabBox(ctx, src.Language)
	if err != nil {
		return r, err
	}
	defer box.Close()
	if version != box.Version {
		return r, errors.New("运行器版本已改变，请刷新环境后重新确认")
	}
	if err = box.Upload(ctx, src.Files); err != nil {
		return r, err
	}

	r.Evidence = domain.LabEvidence{Runner: box.Version, Digest: src.Digest(), Total: len(src.Cases)}
	r.Build = box.Work(ctx, 35*time.Second, nil, build...)
	if r.Build.Status != "" {
		r.Evidence.Status = r.Build.Status
		if r.Evidence.Status == "runtime" {
			r.Evidence.Status = "compile"
		}
		return r, nil
	}
	if buildOnly {
		r.Evidence.Status = "built"
		r.Peak = box.Peak(ctx)
		return r, nil
	}
	if len(tests) > 0 {
		// SQL 断言以第一组用例为夹具，单测与正式运行分别新建内存库。其余语言保持测试进程无输入。
		var fixture []byte
		if src.Language == "sql" {
			fixture = []byte(src.Cases[0].Input)
		}
		test := box.Work(ctx, 12*time.Second, fixture, tests...)
		r.Unit = &test
		if test.Status != "" {
			r.Evidence.Status = test.Status
			return r, nil
		}
	}
	r.Evidence.Status = "passed"
	for _, c := range src.Cases {
		out := box.Work(ctx, 3*time.Second, []byte(c.Input), run...)
		if out.Status != "" {
			r.Cases = append(r.Cases, out)
			r.Evidence.Status = out.Status
			return r, nil
		}
		out.Status = domain.CheckLabOutput(c, out.Out)
		switch out.Status {
		case "observed":
			if r.Evidence.Status == "passed" {
				r.Evidence.Status = "observed"
			}
		case "failed":
			r.Evidence.Status = "failed"
		case "passed":
			r.Evidence.Passed++
		}
		r.Cases = append(r.Cases, out)
	}
	r.Peak = box.Peak(ctx)
	return r, nil
}
