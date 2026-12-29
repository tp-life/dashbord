package practice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	MaxRunCases      = 50
	MaxOutputBytes   = 1 << 20 // 1 MB
	CompileTimeout   = 15 * time.Second
	DefaultCaseLimit = 2 * time.Second
)

// TestCase is one input/expected pair in LeetCode format (one JSON value per input line).
type TestCase struct {
	Name     string `json:"name"`
	Input    string `json:"input"`
	Expected string `json:"expected"`
}

// RunOptions controls comparison and execution limits.
type RunOptions struct {
	UnorderedCmp bool
	FloatTol     float64 // default 1e-5
	CaseTimeout  time.Duration
}

// CompileError represents a Go compiler error mapped back to editor line numbers.
type CompileError struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Message string `json:"message"`
}

// CaseResult is the execution result for a single test case.
type CaseResult struct {
	Name       string `json:"name"`
	Input      string `json:"input"`
	Expected   string `json:"expected"`
	Actual     string `json:"actual"`
	Stdout     string `json:"stdout,omitempty"`
	Error      string `json:"error,omitempty"`
	Passed     bool   `json:"passed"`
	DurationMs int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out,omitempty"`
}

// RunResult is the complete outcome of a local Go test run.
type RunResult struct {
	RunID         string         `json:"run_id,omitempty"`
	Supported     bool           `json:"supported"`
	Unsupported   string         `json:"unsupported_reason,omitempty"`
	CompileOK     bool           `json:"compile_ok"`
	CompileOutput string         `json:"compile_output,omitempty"`
	CompileErrors []CompileError `json:"compile_errors,omitempty"`
	PassedAll     bool           `json:"passed_all"`
	PassedCount   int            `json:"passed_count"`
	TotalCount    int            `json:"total_count"`
	Cases         []CaseResult   `json:"cases"`
}

// SyntaxDiagnostic is a syntax check error from go/parser.
type SyntaxDiagnostic struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Message string `json:"message"`
}

// ProblemMeta mirrors LeetCode's JSON metaData schema.
type ProblemMeta struct {
	Name         string       `json:"name"`
	ClassName    string       `json:"classname"`
	SystemDesign bool         `json:"systemdesign"`
	Manual       bool         `json:"manual"`
	Params       []MetaParam  `json:"params"`
	Return       *MetaReturn  `json:"return"`
	Output       *MetaOutput  `json:"output"`
	Constructor  *MetaMethod  `json:"constructor"`
	Methods      []MetaMethod `json:"methods"`
}

type MetaParam struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type MetaReturn struct {
	Type string `json:"type"`
}

type MetaOutput struct {
	ParamIndex int `json:"paramindex"`
}

type MetaMethod struct {
	Name   string      `json:"name"`
	Params []MetaParam `json:"params"`
	Return *MetaReturn `json:"return"`
}

func ParseMetaData(metaJSON string) (*ProblemMeta, error) {
	metaJSON = strings.TrimSpace(metaJSON)
	if metaJSON == "" {
		return nil, errors.New("缺少题目元数据 (metaData)")
	}
	var m ProblemMeta
	if err := json.Unmarshal([]byte(metaJSON), &m); err != nil {
		return nil, fmt.Errorf("解析题目元数据失败: %w", err)
	}
	return &m, nil
}

func (m *ProblemMeta) IsDesign() bool {
	return m != nil && (m.SystemDesign || m.ClassName != "")
}

// SupportsLocalRun checks whether a problem's metaData can be executed with our Go harness.
func SupportsLocalRun(m *ProblemMeta) (bool, string) {
	if m == nil {
		return false, "缺少题目元数据，不支持本机运行"
	}
	if m.Manual {
		return false, "特殊/交互题型，暂不支持本机运行"
	}
	if m.IsDesign() {
		if m.Constructor != nil {
			for _, p := range m.Constructor.Params {
				if _, ok := lcTypeToGo(p.Type); !ok {
					return false, fmt.Sprintf("暂不支持构造函数参数类型 %s", p.Type)
				}
			}
		}
		for _, meth := range m.Methods {
			for _, p := range meth.Params {
				if _, ok := lcTypeToGo(p.Type); !ok {
					return false, fmt.Sprintf("暂不支持方法参数类型 %s", p.Type)
				}
			}
			if meth.Return != nil && meth.Return.Type != "" && meth.Return.Type != "void" {
				if _, ok := lcTypeToGo(meth.Return.Type); !ok {
					return false, fmt.Sprintf("暂不支持方法返回类型 %s", meth.Return.Type)
				}
			}
		}
		return true, ""
	}
	if m.Name == "" {
		return false, "非 Go 算法题（如 SQL / Shell / 多线程），不支持本机运行"
	}
	for _, p := range m.Params {
		if _, ok := lcTypeToGo(p.Type); !ok {
			return false, fmt.Sprintf("暂不支持参数类型 %s（如特殊指针节点）", p.Type)
		}
	}
	if m.Return != nil && m.Return.Type != "" && m.Return.Type != "void" {
		if _, ok := lcTypeToGo(m.Return.Type); !ok {
			return false, fmt.Sprintf("暂不支持返回类型 %s", m.Return.Type)
		}
	}
	return true, ""
}

func lcTypeToGo(t string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(t))
	norm = strings.ReplaceAll(norm, " ", "")
	switch norm {
	case "integer", "int":
		return "int", true
	case "long", "int64":
		return "int64", true
	case "double", "float", "float64":
		return "float64", true
	case "boolean", "bool":
		return "bool", true
	case "string":
		return "string", true
	case "character", "char", "byte":
		return "byte", true
	case "integer[]", "int[]", "list<integer>", "list<int>":
		return "[]int", true
	case "long[]", "list<long>":
		return "[]int64", true
	case "double[]", "float[]", "list<double>":
		return "[]float64", true
	case "boolean[]", "bool[]", "list<boolean>":
		return "[]bool", true
	case "string[]", "list<string>":
		return "[]string", true
	case "character[]", "char[]", "list<character>":
		return "[]byte", true
	case "integer[][]", "int[][]", "list<list<integer>>", "list<integer[]>":
		return "[][]int", true
	case "long[][]", "list<list<long>>":
		return "[][]int64", true
	case "double[][]", "list<list<double>>":
		return "[][]float64", true
	case "string[][]", "list<list<string>>":
		return "[][]string", true
	case "character[][]", "char[][]":
		return "[][]byte", true
	case "listnode":
		return "*ListNode", true
	case "listnode[]", "list<listnode>":
		return "[]*ListNode", true
	case "treenode":
		return "*TreeNode", true
	case "treenode[]", "list<treenode>":
		return "[]*TreeNode", true
	case "void", "":
		return "void", true
	default:
		return "", false
	}
}

func goExportName(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// standardImports maps package identifiers commonly used in LeetCode Go solutions to their import paths.
var standardImports = map[string]string{
	"bytes":   "bytes",
	"cmp":     "cmp",
	"fmt":     "fmt",
	"heap":    "container/heap",
	"list":    "container/list",
	"maps":    "maps",
	"math":    "math",
	"bits":    "math/bits",
	"rand":    "math/rand",
	"regexp":  "regexp",
	"slices":  "slices",
	"sort":    "sort",
	"strconv": "strconv",
	"strings": "strings",
	"unicode": "unicode",
}

// WrapUserSolution wraps a LeetCode-style Go snippet into a valid `package main` file
// and returns the generated source plus the 0-based line offset before userCode line 1.
func WrapUserSolution(userCode string) (string, int) {
	trimmed := strings.TrimSpace(userCode)
	if strings.HasPrefix(trimmed, "package ") {
		return userCode, 0
	}
	// Detect standard package identifiers used via SelectorExpr (e.g. sort.Ints, math.MaxInt).
	needed := detectUsedStdPackages(userCode)
	var sb strings.Builder
	sb.WriteString("package main\n")
	offset := 1
	if len(needed) > 0 {
		sb.WriteString("import (\n")
		offset++
		for _, imp := range needed {
			sb.WriteString("\t" + strconv.Quote(imp) + "\n")
			offset++
		}
		sb.WriteString(")\n")
		offset++
	}
	sb.WriteString(userCode)
	if !strings.HasSuffix(userCode, "\n") {
		sb.WriteString("\n")
	}
	return sb.String(), offset
}

func detectUsedStdPackages(userCode string) []string {
	fset := token.NewFileSet()
	src := "package main\n" + userCode
	f, err := parser.ParseFile(fset, "solution.go", src, 0)
	if err != nil && f == nil {
		// Fallback regex scan if there's a syntax error so we don't hide the real error behind missing imports.
		found := map[string]bool{}
		for ident, path := range standardImports {
			if strings.Contains(userCode, ident+".") {
				found[path] = true
			}
		}
		return sortedKeys(found)
	}
	found := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if path, exists := standardImports[id.Name]; exists {
				found[path] = true
			}
		}
		return true
	})
	return sortedKeys(found)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// FormatGo formats user Go code using go/format (preserving LeetCode snippet format without package header).
func FormatGo(code string) (string, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "package ") {
		b, err := format.Source([]byte(code))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	wrapped := "package main\n\n" + code + "\n"
	b, err := format.Source([]byte(wrapped))
	if err != nil {
		return "", err
	}
	s := string(b)
	s = strings.TrimPrefix(s, "package main\n\n")
	s = strings.TrimPrefix(s, "package main\n")
	return s, nil
}

// CheckGoSyntax parses user Go code with go/parser and returns line-mapped syntax diagnostics.
func CheckGoSyntax(code string) []SyntaxDiagnostic {
	if strings.TrimSpace(code) == "" {
		return nil
	}
	hasPkg := strings.HasPrefix(strings.TrimSpace(code), "package ")
	src := code
	offset := 0
	if !hasPkg {
		src = "package main\n" + code
		offset = 1
	}
	fset := token.NewFileSet()
	_, err := parser.ParseFile(fset, "solution.go", src, parser.AllErrors)
	if err == nil {
		return nil
	}
	var out []SyntaxDiagnostic
	if el, ok := err.(interface{ Error() string }); ok {
		_ = el
	}
	// scanner.ErrorList is returned by parser.ParseFile
	for _, line := range strings.Split(err.Error(), "\n") {
		if ce, ok := parseGoErrorLine(line, offset); ok {
			out = append(out, SyntaxDiagnostic{Line: ce.Line, Col: ce.Col, Message: ce.Message})
		}
	}
	if len(out) == 0 {
		out = append(out, SyntaxDiagnostic{Line: 1, Col: 1, Message: err.Error()})
	}
	return out
}

// GenerateHarness builds harness.go containing ListNode/TreeNode definitions, JSON helpers, and main().
func GenerateHarness(meta *ProblemMeta) (string, error) {
	if ok, reason := SupportsLocalRun(meta); !ok {
		return "", errors.New(reason)
	}
	var sb strings.Builder
	sb.WriteString(harnessHeader)
	if meta.IsDesign() {
		sb.WriteString(generateDesignMain(meta))
	} else {
		sb.WriteString(generateFuncMain(meta))
	}
	formatted, err := format.Source([]byte(sb.String()))
	if err != nil {
		return sb.String(), nil
	}
	return string(formatted), nil
}

func generateFuncMain(meta *ProblemMeta) string {
	var sb strings.Builder
	sb.WriteString("func runCase(lines []string) (string, error) {\n")
	sb.WriteString(fmt.Sprintf("\tif len(lines) < %d {\n\t\treturn \"\", fmt.Errorf(\"用例输入行数不足：需要 %d 行，实际 %%d 行\", len(lines))\n\t}\n", len(meta.Params), len(meta.Params)))
	var callArgs []string
	for i, p := range meta.Params {
		goType, _ := lcTypeToGo(p.Type)
		argVar := fmt.Sprintf("arg%d", i)
		callArgs = append(callArgs, argVar)
		sb.WriteString(fmt.Sprintf("\t%s, err := %s(lines[%d])\n", argVar, parseHelperFor(goType), i))
		sb.WriteString(fmt.Sprintf("\tif err != nil { return \"\", fmt.Errorf(\"参数 %s 解析失败: %%w\", err) }\n", p.Name))
	}

	retType := "void"
	if meta.Return != nil && meta.Return.Type != "" {
		if gt, ok := lcTypeToGo(meta.Return.Type); ok {
			retType = gt
		}
	}
	if retType == "void" {
		sb.WriteString(fmt.Sprintf("\t%s(%s)\n", meta.Name, strings.Join(callArgs, ", ")))
		idx := 0
		if meta.Output != nil && meta.Output.ParamIndex >= 0 && meta.Output.ParamIndex < len(meta.Params) {
			idx = meta.Output.ParamIndex
		}
		if len(meta.Params) > 0 {
			pType, _ := lcTypeToGo(meta.Params[idx].Type)
			sb.WriteString(fmt.Sprintf("\treturn %s(arg%d), nil\n", formatHelperFor(pType), idx))
		} else {
			sb.WriteString("\treturn \"null\", nil\n")
		}
	} else {
		sb.WriteString(fmt.Sprintf("\tres := %s(%s)\n", meta.Name, strings.Join(callArgs, ", ")))
		sb.WriteString(fmt.Sprintf("\treturn %s(res), nil\n", formatHelperFor(retType)))
	}
	sb.WriteString("}\n")
	return sb.String()
}

func generateDesignMain(meta *ProblemMeta) string {
	var sb strings.Builder
	sb.WriteString("func runCase(lines []string) (string, error) {\n")
	sb.WriteString("\tif len(lines) < 2 { return \"\", fmt.Errorf(\"设计类用例需要 2 行输入（方法名数组与参数数组）\") }\n")
	sb.WriteString("\tvar ops []string\n")
	sb.WriteString("\tif err := json.Unmarshal([]byte(lines[0]), &ops); err != nil { return \"\", fmt.Errorf(\"方法序列解析失败: %w\", err) }\n")
	sb.WriteString("\tvar rawArgs [][]json.RawMessage\n")
	sb.WriteString("\tif err := json.Unmarshal([]byte(lines[1]), &rawArgs); err != nil { return \"\", fmt.Errorf(\"参数序列解析失败: %w\", err) }\n")
	sb.WriteString("\tif len(ops) != len(rawArgs) { return \"\", fmt.Errorf(\"方法数与参数数不一致\") }\n")
	sb.WriteString("\tif len(ops) == 0 { return \"[]\", nil }\n")
	sb.WriteString("\tresults := make([]json.RawMessage, 0, len(ops))\n")

	// Constructor
	var ctorArgs []string
	if meta.Constructor != nil {
		for i, p := range meta.Constructor.Params {
			gt, _ := lcTypeToGo(p.Type)
			v := fmt.Sprintf("cArg%d", i)
			ctorArgs = append(ctorArgs, v)
			sb.WriteString(fmt.Sprintf("\t%s, err := %s(string(rawArgs[0][%d]))\n", v, parseHelperFor(gt), i))
			sb.WriteString("\tif err != nil { return \"\", err }\n")
		}
	}
	sb.WriteString(fmt.Sprintf("\tobj := Constructor(%s)\n", strings.Join(ctorArgs, ", ")))
	sb.WriteString("\tresults = append(results, json.RawMessage(\"null\"))\n")
	sb.WriteString("\tfor i := 1; i < len(ops); i++ {\n")
	sb.WriteString("\t\tswitch ops[i] {\n")
	for _, meth := range meta.Methods {
		sb.WriteString(fmt.Sprintf("\t\tcase %q:\n", meth.Name))
		var mArgs []string
		for j, p := range meth.Params {
			gt, _ := lcTypeToGo(p.Type)
			v := fmt.Sprintf("mArg%d", j)
			mArgs = append(mArgs, v)
			sb.WriteString(fmt.Sprintf("\t\t\t%s, err := %s(string(rawArgs[i][%d]))\n", v, parseHelperFor(gt), j))
			sb.WriteString("\t\t\tif err != nil { return \"\", err }\n")
		}
		goMeth := goExportName(meth.Name)
		retType := "void"
		if meth.Return != nil && meth.Return.Type != "" {
			if gt, ok := lcTypeToGo(meth.Return.Type); ok {
				retType = gt
			}
		}
		if retType == "void" {
			sb.WriteString(fmt.Sprintf("\t\t\tobj.%s(%s)\n", goMeth, strings.Join(mArgs, ", ")))
			sb.WriteString("\t\t\tresults = append(results, json.RawMessage(\"null\"))\n")
		} else {
			sb.WriteString(fmt.Sprintf("\t\t\tr := obj.%s(%s)\n", goMeth, strings.Join(mArgs, ", ")))
			sb.WriteString(fmt.Sprintf("\t\t\tresults = append(results, json.RawMessage(%s(r)))\n", formatHelperFor(retType)))
		}
	}
	sb.WriteString("\t\tdefault:\n\t\t\treturn \"\", fmt.Errorf(\"未知方法: %s\", ops[i])\n")
	sb.WriteString("\t\t}\n\t}\n")
	sb.WriteString("\tb, _ := json.Marshal(results)\n\treturn string(b), nil\n}\n")
	return sb.String()
}

func parseHelperFor(goType string) string {
	switch goType {
	case "int":
		return "parseInt"
	case "int64":
		return "parseInt64"
	case "float64":
		return "parseFloat64"
	case "bool":
		return "parseBool"
	case "string":
		return "parseString"
	case "byte":
		return "parseByte"
	case "[]int":
		return "parseIntSlice"
	case "[]int64":
		return "parseInt64Slice"
	case "[]float64":
		return "parseFloat64Slice"
	case "[]bool":
		return "parseBoolSlice"
	case "[]string":
		return "parseStringSlice"
	case "[]byte":
		return "parseByteSlice"
	case "[][]int":
		return "parseInt2D"
	case "[][]int64":
		return "parseInt642D"
	case "[][]float64":
		return "parseFloat642D"
	case "[][]string":
		return "parseString2D"
	case "[][]byte":
		return "parseByte2D"
	case "*ListNode":
		return "parseListNode"
	case "[]*ListNode":
		return "parseListNodeSlice"
	case "*TreeNode":
		return "parseTreeNode"
	case "[]*TreeNode":
		return "parseTreeNodeSlice"
	default:
		return "parseString"
	}
}

func formatHelperFor(goType string) string {
	switch goType {
	case "byte":
		return "formatByte"
	case "[]byte":
		return "formatByteSlice"
	case "[][]byte":
		return "formatByte2D"
	case "*ListNode":
		return "formatListNode"
	case "[]*ListNode":
		return "formatListNodeSlice"
	case "*TreeNode":
		return "formatTreeNode"
	case "[]*TreeNode":
		return "formatTreeNodeSlice"
	default:
		return "formatJSON"
	}
}

// ResolveGoBinary locates the Go compiler binary (local setting overrides PATH).
func ResolveGoBinary(localPath string) (string, error) {
	if p := strings.TrimSpace(localPath); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		return "", fmt.Errorf("设置的 Go 路径无效: %s", p)
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	// Check common installation locations on Linux/macOS
	for _, cand := range []string{"/usr/local/go/bin/go", "/usr/bin/go"} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("未找到 Go 工具链，请在「学习 → 设置」中配置本机 go 路径")
}

// RunCases compiles userCode with a generated harness and runs up to 50 test cases locally.
// RunGuard, when set, must return nil before any code is compiled or executed (server profile:
// running code on the server needs the practice.run capability). Set once at startup.
var RunGuard func() error

func RunCases(ctx context.Context, goBin, workDir string, meta *ProblemMeta, userCode string, cases []TestCase, opts RunOptions) (*RunResult, error) {
	if RunGuard != nil {
		if err := RunGuard(); err != nil {
			return nil, err
		}
	}
	res := &RunResult{
		Supported: true,
		Cases:     []CaseResult{},
	}
	if ok, reason := SupportsLocalRun(meta); !ok {
		res.Supported = false
		res.Unsupported = reason
		return res, nil
	}
	if len(cases) > MaxRunCases {
		cases = cases[:MaxRunCases]
	}
	res.TotalCount = len(cases)

	resolvedGo, err := ResolveGoBinary(goBin)
	if err != nil {
		return nil, err
	}
	if opts.CaseTimeout <= 0 {
		opts.CaseTimeout = DefaultCaseLimit
	}
	if opts.FloatTol <= 0 {
		opts.FloatTol = 1e-5
	}

	harnessSrc, err := GenerateHarness(meta)
	if err != nil {
		return nil, err
	}
	solSrc, lineOffset := WrapUserSolution(userCode)

	runRoot := filepath.Join(workDir, "run")
	if err := os.MkdirAll(runRoot, 0o755); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp(runRoot, "lc-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module lcrun\n\ngo 1.22\n"), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "harness.go"), []byte(harnessSrc), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "solution.go"), []byte(solSrc), 0o644); err != nil {
		return nil, err
	}

	// Step 1: Compile once with 15s timeout, shared GOCACHE, GOFLAGS=-mod=mod, GOPROXY=off.
	compCtx, compCancel := context.WithTimeout(ctx, CompileTimeout)
	defer compCancel()
	binPath := filepath.Join(tmpDir, "runner")
	buildCmd := exec.CommandContext(compCtx, resolvedGo, "build", "-o", binPath, ".")
	buildCmd.Dir = tmpDir
	buildCmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")
	var compBuf bytes.Buffer
	buildCmd.Stdout = &compBuf
	buildCmd.Stderr = &compBuf
	if err := buildCmd.Run(); err != nil {
		rawOut := compBuf.String()
		if errors.Is(compCtx.Err(), context.DeadlineExceeded) {
			rawOut = "编译超时（超过 15 秒）\n" + rawOut
		}
		res.CompileOK = false
		res.CompileOutput = rawOut
		res.CompileErrors = parseCompileErrors(rawOut, lineOffset)
		return res, nil
	}
	res.CompileOK = true

	// Step 2: Execute each case in an isolated process with per-case timeout & 1MB output cap.
	passedCount := 0
	for idx, tc := range cases {
		inPath := filepath.Join(tmpDir, fmt.Sprintf("in_%d.txt", idx))
		outPath := filepath.Join(tmpDir, fmt.Sprintf("out_%d.json", idx))
		_ = os.WriteFile(inPath, []byte(tc.Input), 0o644)

		caseCtx, caseCancel := context.WithTimeout(ctx, opts.CaseTimeout)
		cmd := exec.CommandContext(caseCtx, binPath, inPath, outPath)
		cmd.Dir = tmpDir
		outCap := &limitedBuffer{limit: MaxOutputBytes}
		cmd.Stdout = outCap
		cmd.Stderr = outCap
		t0 := time.Now()
		runErr := cmd.Run()
		durMs := time.Since(t0).Milliseconds()
		caseCancel()

		cr := CaseResult{
			Name:       tc.Name,
			Input:      tc.Input,
			Expected:   strings.TrimSpace(tc.Expected),
			Stdout:     outCap.String(),
			DurationMs: durMs,
		}
		if cr.Name == "" {
			cr.Name = fmt.Sprintf("用例 %d", idx+1)
		}
		if errors.Is(caseCtx.Err(), context.DeadlineExceeded) {
			cr.TimedOut = true
			cr.Error = fmt.Sprintf("运行超时（超过 %v）", opts.CaseTimeout)
		} else if runErr != nil {
			cr.Error = fmt.Sprintf("运行错误: %v", runErr)
			if cr.Stdout != "" {
				cr.Error = strings.TrimSpace(cr.Stdout)
			}
		} else {
			raw, rerr := os.ReadFile(outPath)
			if rerr != nil {
				cr.Error = "未产生输出结果"
			} else {
				var payload struct {
					Result string `json:"result"`
					Error  string `json:"error"`
				}
				if json.Unmarshal(raw, &payload) == nil {
					if payload.Error != "" {
						cr.Error = payload.Error
					} else {
						cr.Actual = strings.TrimSpace(payload.Result)
						if cr.Expected == "" {
							cr.Passed = true
						} else {
							cr.Passed = CompareOutputs(cr.Expected, cr.Actual, opts.UnorderedCmp, opts.FloatTol)
						}
					}
				}
			}
		}
		if cr.Passed {
			passedCount++
		}
		res.Cases = append(res.Cases, cr)
	}
	res.PassedCount = passedCount
	res.PassedAll = res.CompileOK && len(cases) > 0 && passedCount == len(cases)
	return res, nil
}

// CompareOutputs compares expected and actual LeetCode JSON outputs with optional float tolerance and unordered slices.
func CompareOutputs(expected, actual string, unordered bool, floatTol float64) bool {
	if floatTol <= 0 {
		floatTol = 1e-5
	}
	expected = strings.TrimSpace(expected)
	actual = strings.TrimSpace(actual)
	if expected == actual {
		return true
	}
	var ev, av any
	if err := json.Unmarshal([]byte(expected), &ev); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(actual), &av); err != nil {
		return false
	}
	return compareValues(ev, av, unordered, floatTol)
}

func compareValues(a, b any, unordered bool, tol float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	switch va := a.(type) {
	case float64:
		vb, ok := b.(float64)
		if !ok {
			return false
		}
		return math.Abs(va-vb) <= tol
	case bool:
		vb, ok := b.(bool)
		return ok && va == vb
	case string:
		vb, ok := b.(string)
		return ok && va == vb
	case []any:
		vb, ok := b.([]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		if !unordered {
			for i := range va {
				if !compareValues(va[i], vb[i], false, tol) {
					return false
				}
			}
			return true
		}
		// Unordered comparison: canonicalize elements (also recursively sorting inner slices)
		sa := canonicalSlice(va)
		sb := canonicalSlice(vb)
		if len(sa) != len(sb) {
			return false
		}
		for i := range sa {
			if sa[i] != sb[i] {
				return false
			}
		}
		return true
	default:
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		return string(ja) == string(jb)
	}
}

func canonicalSlice(s []any) []string {
	out := make([]string, len(s))
	for i, item := range s {
		if sub, ok := item.([]any); ok {
			parts := canonicalSlice(sub)
			out[i] = "[" + strings.Join(parts, ",") + "]"
		} else {
			b, _ := json.Marshal(item)
			out[i] = string(b)
		}
	}
	sort.Strings(out)
	return out
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if l.buf.Len() < l.limit {
		rem := l.limit - l.buf.Len()
		if len(p) > rem {
			l.buf.Write(p[:rem])
			l.truncated = true
		} else {
			l.buf.Write(p)
		}
	} else {
		l.truncated = true
	}
	return n, nil
}

func (l *limitedBuffer) String() string {
	s := l.buf.String()
	if l.truncated {
		s += "\n... (输出超过 1MB，已截断)"
	}
	return s
}

var goErrLineRe = regexp.MustCompile(`(?:\./)?solution\.go:(\d+):(\d+):\s*(.+)`)
var goErrLineNoColRe = regexp.MustCompile(`(?:\./)?solution\.go:(\d+):\s*(.+)`)

func parseCompileErrors(out string, lineOffset int) []CompileError {
	var errs []CompileError
	for _, line := range strings.Split(out, "\n") {
		if ce, ok := parseGoErrorLine(line, lineOffset); ok {
			errs = append(errs, ce)
		}
	}
	return errs
}

func parseGoErrorLine(line string, lineOffset int) (CompileError, bool) {
	if m := goErrLineRe.FindStringSubmatch(line); len(m) == 4 {
		ln, _ := strconv.Atoi(m[1])
		col, _ := strconv.Atoi(m[2])
		mapped := ln - lineOffset
		if mapped < 1 {
			mapped = 1
		}
		return CompileError{Line: mapped, Col: col, Message: strings.TrimSpace(m[3])}, true
	}
	if m := goErrLineNoColRe.FindStringSubmatch(line); len(m) == 3 {
		ln, _ := strconv.Atoi(m[1])
		mapped := ln - lineOffset
		if mapped < 1 {
			mapped = 1
		}
		return CompileError{Line: mapped, Col: 1, Message: strings.TrimSpace(m[2])}, true
	}
	return CompileError{}, false
}

const harnessHeader = `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type ListNode struct {
	Val  int
	Next *ListNode
}

type TreeNode struct {
	Val   int
	Left  *TreeNode
	Right *TreeNode
}

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: runner <in> <out>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		writeOut(os.Args[2], "", err.Error())
		return
	}
	rawLines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var lines []string
	for _, l := range rawLines {
		t := strings.TrimSpace(l)
		if t != "" {
			lines = append(lines, t)
		}
	}
	res, err := runCase(lines)
	if err != nil {
		writeOut(os.Args[2], "", err.Error())
		return
	}
	writeOut(os.Args[2], res, "")
}

func writeOut(path, result, errMsg string) {
	b, _ := json.Marshal(map[string]string{"result": result, "error": errMsg})
	_ = os.WriteFile(path, b, 0o644)
}

func parseInt(s string) (int, error) { var v int; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseInt64(s string) (int64, error) { var v int64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseFloat64(s string) (float64, error) { var v float64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseBool(s string) (bool, error) { var v bool; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseString(s string) (string, error) { var v string; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseByte(s string) (byte, error) {
	var str string
	if err := json.Unmarshal([]byte(s), &str); err != nil || len(str) == 0 {
		return 0, fmt.Errorf("invalid char %q", s)
	}
	return str[0], nil
}
func parseIntSlice(s string) ([]int, error) { var v []int; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseInt64Slice(s string) ([]int64, error) { var v []int64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseFloat64Slice(s string) ([]float64, error) { var v []float64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseBoolSlice(s string) ([]bool, error) { var v []bool; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseStringSlice(s string) ([]string, error) { var v []string; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseByteSlice(s string) ([]byte, error) {
	var arr []string
	if err := json.Unmarshal([]byte(s), &arr); err != nil { return nil, err }
	out := make([]byte, len(arr))
	for i, c := range arr {
		if len(c) > 0 { out[i] = c[0] }
	}
	return out, nil
}
func parseInt2D(s string) ([][]int, error) { var v [][]int; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseInt642D(s string) ([][]int64, error) { var v [][]int64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseFloat642D(s string) ([][]float64, error) { var v [][]float64; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseString2D(s string) ([][]string, error) { var v [][]string; err := json.Unmarshal([]byte(s), &v); return v, err }
func parseByte2D(s string) ([][]byte, error) {
	var arr [][]string
	if err := json.Unmarshal([]byte(s), &arr); err != nil { return nil, err }
	out := make([][]byte, len(arr))
	for i, row := range arr {
		out[i] = make([]byte, len(row))
		for j, c := range row {
			if len(c) > 0 { out[i][j] = c[0] }
		}
	}
	return out, nil
}
func parseListNode(s string) (*ListNode, error) {
	arr, err := parseIntSlice(s)
	if err != nil { return nil, err }
	dummy := &ListNode{}
	cur := dummy
	for _, v := range arr {
		cur.Next = &ListNode{Val: v}
		cur = cur.Next
	}
	return dummy.Next, nil
}
func parseListNodeSlice(s string) ([]*ListNode, error) {
	arr, err := parseInt2D(s)
	if err != nil { return nil, err }
	out := make([]*ListNode, len(arr))
	for i, row := range arr {
		dummy := &ListNode{}
		cur := dummy
		for _, v := range row {
			cur.Next = &ListNode{Val: v}
			cur = cur.Next
		}
		out[i] = dummy.Next
	}
	return out, nil
}
func parseTreeNode(s string) (*TreeNode, error) {
	var arr []*int
	if err := json.Unmarshal([]byte(s), &arr); err != nil { return nil, err }
	if len(arr) == 0 || arr[0] == nil { return nil, nil }
	root := &TreeNode{Val: *arr[0]}
	q := []*TreeNode{root}
	i := 1
	for len(q) > 0 && i < len(arr) {
		node := q[0]
		q = q[1:]
		if i < len(arr) && arr[i] != nil {
			node.Left = &TreeNode{Val: *arr[i]}
			q = append(q, node.Left)
		}
		i++
		if i < len(arr) && arr[i] != nil {
			node.Right = &TreeNode{Val: *arr[i]}
			q = append(q, node.Right)
		}
		i++
	}
	return root, nil
}
func parseTreeNodeSlice(s string) ([]*TreeNode, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil { return nil, err }
	out := make([]*TreeNode, len(raw))
	for i, r := range raw {
		n, err := parseTreeNode(string(r))
		if err != nil { return nil, err }
		out[i] = n
	}
	return out, nil
}

func formatJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
func formatByte(b byte) string { return formatJSON(string([]byte{b})) }
func formatByteSlice(bs []byte) string {
	out := make([]string, len(bs))
	for i, b := range bs { out[i] = string([]byte{b}) }
	return formatJSON(out)
}
func formatByte2D(bs [][]byte) string {
	out := make([][]string, len(bs))
	for i, row := range bs {
		out[i] = make([]string, len(row))
		for j, b := range row { out[i][j] = string([]byte{b}) }
	}
	return formatJSON(out)
}
func formatListNode(head *ListNode) string {
	out := []int{}
	for cur, steps := head, 0; cur != nil && steps < 100000; cur, steps = cur.Next, steps+1 {
		out = append(out, cur.Val)
	}
	return formatJSON(out)
}
func formatListNodeSlice(heads []*ListNode) string {
	out := make([]json.RawMessage, len(heads))
	for i, h := range heads { out[i] = json.RawMessage(formatListNode(h)) }
	return formatJSON(out)
}
func formatTreeNode(root *TreeNode) string {
	if root == nil { return "[]" }
	var out []*int
	q := []*TreeNode{root}
	for len(q) > 0 && len(out) < 100000 {
		node := q[0]
		q = q[1:]
		if node == nil {
			out = append(out, nil)
			continue
		}
		v := node.Val
		out = append(out, &v)
		q = append(q, node.Left, node.Right)
	}
	for len(out) > 0 && out[len(out)-1] == nil {
		out = out[:len(out)-1]
	}
	return formatJSON(out)
}
func formatTreeNodeSlice(roots []*TreeNode) string {
	out := make([]json.RawMessage, len(roots))
	for i, r := range roots { out[i] = json.RawMessage(formatTreeNode(r)) }
	return formatJSON(out)
}
`
