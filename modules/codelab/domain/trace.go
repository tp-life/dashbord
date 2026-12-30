// 源码追踪仅从已选函数提取静态候选，不运行仓库程序。调用和动态分派分别列出，不能把名称匹配当作运行证明。
package domain

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"text/scanner"
)

// Function 是一次性解析结果。内容指纹仅用于比较两份函数定义，源码和摘要都不提供给其他业务模块。
type Function struct {
	Line      int
	Calls     []string
	Unknown   []string
	Digest    [32]byte
	Truncated bool
}

var ErrDefinition = errors.New("未找到唯一函数定义，请检查版本、文件和函数名")

// record 接收调用标识及是否动态分派，无返回值。每类只显示前 80 个不同名称，保留首次出现次序并标注截断。
func (f *Function) record(name string, uncertain bool) {
	list := &f.Calls
	if uncertain {
		list = &f.Unknown
	}
	if slices.Contains(*list, name) {
		return
	}
	if len(*list) >= 80 || len(name) > 160 {
		f.Truncated = true
		return
	}
	*list = append(*list, name)
}

// InspectFunction 接收扩展名、已限定大小的文件内容与函数名，返回唯一函数或解析错误。仅支持 Go 与常见 C 函数定义。
func InspectFunction(ext string, raw []byte, symbol string) (Function, error) {
	if ext == ".go" {
		return inspectGo(raw, symbol)
	}
	if ext == ".c" || ext == ".h" {
		return inspectC(raw, symbol)
	}
	return Function{}, errors.New("当前仅能静态追踪 Go 与 C 文件")
}

// inspectGo 接收 Go 源文本及函数名，返回不依赖类型加载的调用候选。无法判定接收器类型或函数值时单独列为未解析。
func inspectGo(raw []byte, symbol string) (Function, error) {
	var item Function
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "", raw, 0)
	if err != nil {
		return item, ErrDefinition
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Name.Name != symbol {
			continue
		}
		if item.Line != 0 {
			return Function{}, ErrDefinition
		}
		// 忽略源码中修改行号的编译指令，阅读器按实际文件字节定位。
		start := fs.PositionFor(fn.Pos(), false)
		item.Line = start.Line
		item.Digest = sha256.Sum256(raw[start.Offset:fs.PositionFor(fn.End(), false).Offset])
		// 回调接收语法节点，返回是否继续向下遍历。函数文字中的调用可能延后执行，仅列出潜在边。
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch v := call.Fun.(type) {
			case *ast.Ident:
				if v.Obj != nil && v.Obj.Kind == ast.Typ {
					return true
				}
				item.record(v.Name, v.Obj != nil && v.Obj.Kind != ast.Fun)
			case *ast.SelectorExpr:
				item.record(v.Sel.Name, true)
			default:
				item.record("函数值、泛型或间接调用", true)
			}
			return true
		})
	}
	if item.Line == 0 {
		return item, ErrDefinition
	}
	return item, nil
}

// cToken 保存 C 词法片段的物理位置。跳过注释、字符串内部与字符字面量内部的伪调用。
type cToken struct {
	name         string
	line, offset int
	ident        bool
}

// skipCLiteral 接收已读到开引号的扫描器 scan 与引号字符 quote（rune），返回是否找到配对结束符。
// C 允许一到三位八进制转义，Go 扫描器却要求三位。追踪只需识别字面量边界，不解码其内容，
// 从而避免合法的空字符使整份文件失效，也避免把常量中的括号和函数名计入调用路径。
func skipCLiteral(scan *scanner.Scanner, quote rune) bool {
	for {
		switch c := scan.Next(); c {
		case scanner.EOF, '\n', '\r':
			return false
		case quote:
			return true
		case '\\':
			// 转义后的引号不结束字面量。续行同时支持 LF 和 CRLF，保留扫描器真实行号及字节偏移。
			next := scan.Next()
			if next == scanner.EOF || next == '\r' && scan.Next() != '\n' {
				return false
			}
		}
	}
}

// inspectC 接收 C 文件和函数名，返回常见定义内的直接调用候选或无法唯一定位错误。
// 只扫描一次括号配对。宏与条件编译未展开，函数指针及成员调用必须由学习者在实际路径上验证。
func inspectC(raw []byte, symbol string) (Function, error) {
	var scan scanner.Scanner
	scan.Init(bytes.NewReader(raw))
	scan.Mode = scanner.ScanIdents | scanner.ScanComments | scanner.SkipComments
	// 错误回调接收扫描器与错误文本，无返回值。不得将仓库内容写入宿主日志，解析不完整时拒绝判断。
	scan.Error = func(*scanner.Scanner, string) {}
	var tokens []cToken
	var stack []int
	pairs := map[int]int{}
	for tok := scan.Scan(); tok != scanner.EOF; tok = scan.Scan() {
		if len(tokens) > 180000 {
			return Function{}, ErrDefinition
		}
		i := len(tokens)
		tokens = append(tokens, cToken{scan.TokenText(), scan.Line, scan.Offset, tok == scanner.Ident})
		switch tok {
		case '\'', '"':
			if !skipCLiteral(&scan, tok) {
				return Function{}, ErrDefinition
			}
		case '(', '{':
			stack = append(stack, i)
		case ')', '}':
			if len(stack) == 0 {
				return Function{}, ErrDefinition
			}
			open := stack[len(stack)-1]
			if (tok == ')') != (tokens[open].name == "(") {
				return Function{}, ErrDefinition
			}
			stack = stack[:len(stack)-1]
			pairs[open] = i
		}
	}
	if len(stack) != 0 || scan.ErrorCount > 0 {
		return Function{}, ErrDefinition
	}
	var item Function
	for i, t := range tokens {
		if t.name != symbol || i+1 >= len(tokens) || tokens[i+1].name != "(" {
			continue
		}
		begin := pairs[i+1] + 1
		if begin >= len(tokens) || tokens[begin].name != "{" {
			continue
		}
		if item.Line != 0 {
			return Function{}, ErrDefinition
		}
		end := pairs[begin]
		item.Line = t.line
		item.Digest = sha256.Sum256(raw[t.offset : tokens[end].offset+1])
		for j := begin + 1; j < end; j++ {
			if tokens[j].name != "(" {
				continue
			}
			prev := tokens[j-1]
			if prev.name == ")" || prev.name == "]" {
				item.record("间接调用或表达式", true)
			}
			if !prev.ident || strings.Contains(" if for while switch sizeof return _Alignof typeof ", " "+prev.name+" ") {
				continue
			}
			item.record(prev.name, tokens[j-2].name == "." || tokens[j-2].name == ">")
		}
	}
	if item.Line == 0 {
		return item, ErrDefinition
	}
	return item, nil
}
