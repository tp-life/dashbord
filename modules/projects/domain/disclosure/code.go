// 项目助手的源码与差异取材规则只处理已经核对身份的字节，不访问文件系统、Git、模型或同步服务。
package disclosure

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
)

// CodeSelection 只接受服务端给出的文件标识。源码和差异独立授权，选择差异不能沿用源码行范围。
type CodeSelection struct {
	Commit string `json:"commit"`
	File   string `json:"file"`
	Mode   string `json:"mode"`
	From   int    `json:"from,omitempty"`
	To     int    `json:"to,omitempty"`
}

var errCodeSelection = errors.New("请选择单个可共享的源码选段或完整的短差异")

// AllowedSource 接收 name（树内相对路径），返回文件是否可以进入源码选择器，无异常。
// 只开放已识别的源码扩展，排除普通配置、隐藏目录、凭据目录、生成映射和压缩文件，避免把任意仓库对象当作源码。
func AllowedSource(name string) bool {
	if !AllowedPath(name) || !utf8.ValidString(name) {
		return false
	}
	lower := strings.ToLower(name)
	if strings.Contains(lower, ".min.") || strings.Contains(lower, ".env") {
		return false
	}
	switch path.Ext(lower) {
	case ".go", ".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".kt", ".swift", ".cs", ".py", ".rb", ".php", ".js", ".jsx", ".ts", ".tsx", ".vue", ".svelte", ".css", ".scss", ".dart", ".scala", ".lua":
		return true
	}
	return false
}

// Validate 无参数，返回完整身份或选择范围错误。差异必须逐文件明确确认，不能把无效源码范围解释为发送全部。
// 用减法约束行数，避免对外部传入的大整数做加法造成越界。
func (s CodeSelection) Validate() error {
	if !revisionID.MatchString(s.Commit) || len(s.File) != 64 || !revisionID.MatchString(s.File) {
		return errCodeSelection
	}
	if s.Mode == "diff" && s.From == 0 && s.To == 0 {
		return nil
	}
	if s.Mode == "code" && s.From >= 1 && s.To >= s.From && s.To-s.From < 80 {
		return nil
	}
	return errCodeSelection
}

// SourceText 接收 raw（完整普通文件内容），返回规范文本或拒绝错误。先整份排查二进制和密钥块，防止截取中段后脱离敏感标记。
// 差异的两侧也须分别通过检查，不能依赖 Git 补丁中的部分行判断原始文件是否可分享。
func SourceText(raw []byte) (string, error) {
	if len(raw) > 256<<10 || !utf8.Valid(raw) {
		return "", errCodeSelection
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.ContainsAny(text, "\x00\r") || strings.Contains(text, "-----BEGIN") || strings.Contains(text, "-----END") {
		return "", errCodeSelection
	}
	return text, nil
}

// Extract 接收 text（完整已核验的当前版本），返回限定行段或敏感内容、超限及空范围错误。
// 短文件只显示实际存在的行号。正文拒绝自动扩行和静默截断，以免对不完整的代码作出错误判断。
func (s CodeSelection) Extract(text string) (string, error) {
	if s.Validate() != nil || s.Mode != "code" {
		return "", errCodeSelection
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	last := min(s.To, len(lines))
	if s.From > last {
		return "", errCodeSelection
	}
	selected := strings.Join(lines[s.From-1:last], "\n")
	if len(selected) > 4000 || strings.TrimSpace(selected) == "" || safetext.Clean(selected) != selected {
		return "", errCodeSelection
	}
	return fmt.Sprintf("源码（第 %d 至 %d 行）\n%s", s.From, last, selected), nil
}

// 只提取数字行号。Git 默认会把上方函数签名放在第二个 @@ 之后，未经选择的上下文不能随差异带出。
var hunkRange = regexp.MustCompile(`^@@ -[0-9]+(,[0-9]+)? \+[0-9]+(,[0-9]+)? @@`)

// ShortDiff 接收 patch（单个普通文件的零上下文统一差异），返回行号及增删行或格式、内容与大小错误。
// 对文件头、路径、对象标识、未换行标记和上下文不作外发。每行先去掉增删前缀再判断敏感字符，避免减号改变过滤边界。
func ShortDiff(patch []byte) (string, error) {
	if len(patch) > 128<<10 || !utf8.Valid(patch) || strings.IndexByte(string(patch), 0) >= 0 {
		return "", errCodeSelection
	}
	var result strings.Builder
	changed := 0
	for _, line := range strings.Split(strings.TrimSuffix(string(patch), "\n"), "\n") {
		if header := hunkRange.FindString(line); header != "" {
			result.WriteString(header + "\n")
			continue
		}
		if result.Len() == 0 || strings.HasPrefix(line, `\ `) {
			continue
		}
		if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
			return "", errCodeSelection
		}
		text := strings.TrimSuffix(line[1:], "\r")
		changed++
		if changed > 80 || safetext.Clean(text) != text {
			return "", errCodeSelection
		}
		result.WriteString(line[:1] + text + "\n")
	}
	if changed == 0 || result.Len() > 4000 || safetext.Clean(result.String()) != result.String() {
		return "", errCodeSelection
	}
	return "单文件差异（仅增删行）\n" + strings.TrimSuffix(result.String(), "\n"), nil
}

// WholeFileDiff 接收 text（已检查的完整源码）与 added（新增为真、删除为假），返回统一格式的增删行或上限错误。
// 只有一侧存在时不尝试创建临时文件或空对象。整份新增或删除必须在同一预览内核对，不能只发其中一段。
func WholeFileDiff(text string, added bool) (string, error) {
	if text == "" || len(text) > 4000 {
		return "", errCodeSelection
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) > 80 {
		return "", errCodeSelection
	}
	header, prefix := "@@ -1,%d +0,0 @@\n", "-"
	if added {
		header, prefix = "@@ -0,0 +1,%d @@\n", "+"
	}
	return ShortDiff([]byte(fmt.Sprintf(header, len(lines)) + prefix + strings.Join(lines, "\n"+prefix) + "\n"))
}
