// 编程实验室由项目、不可变版本、文件和用例组成。运行结果与版本分离，只有显式保存的验证摘要可以成为历史的一部分。
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// LabFile 只接受工作区根目录下的源文件。入口固定以免把文件名当成运行参数或允许读取本机路径。
type LabFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// LabCase 的 Check 为真时比较标准输出，空串也可作为预期结果。只观察输出的用例不计通过。
type LabCase struct {
	Name     string `json:"name"`
	Input    string `json:"input"`
	Expected string `json:"expected"`
	Check    bool   `json:"check"`
}

// LabSource 包含完整可重放输入，题目描述属于本次修订，不依赖将来可能更新的外部题面或本机缓存。
type LabSource struct {
	Title    string    `json:"title"`
	Task     string    `json:"task"`
	Language string    `json:"language"`
	Files    []LabFile `json:"files"`
	Cases    []LabCase `json:"cases"`
}

// LabEvidence 仅保留本机签发的客观运行摘要。日志、资源采样、启动命令及许可不得进入此类型。
type LabEvidence struct {
	Digest string `json:"digest"`
	Runner string `json:"runner"`
	At     int64  `json:"at"`
	Status string `json:"status"`
	Passed int    `json:"passed"`
	Total  int    `json:"total"`
}

// LabRevision 是不可变保存点。根版本号就是项目号；并发分支由用户核对后以全部末端为父项新增版本。
type LabRevision struct {
	Work     *CacheWork   `json:"work,omitempty"`
	ID       string       `json:"id"`
	Project  string       `json:"project"`
	Parents  []string     `json:"parents,omitempty"`
	Seq      int          `json:"seq"`
	At       int64        `json:"at"`
	Source   LabSource    `json:"source"`
	Notes    string       `json:"notes,omitempty"`
	Evidence *LabEvidence `json:"evidence,omitempty"`
}

// LabEntry 接收语言编号，返回固定入口名。未知语言返回空，不能借自定义扩展名启动任意解释器。
func LabEntry(language string) string {
	switch language {
	case "go":
		return "main.go"
	case "python":
		return "main.py"
	case "javascript":
		return "main.js"
	case "typescript":
		return "main.ts"
	case "java":
		return "Main.java"
	case "cpp":
		return "main.cpp"
	case "rust":
		return "main.rs"
	case "sql":
		return "main.sql"
	case "shell":
		return "main.sh"
	}
	return ""
}

var labFilename = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,47}\.[a-z]{1,4}$`)
var labID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// acceptsLabFile 接收语言、固定入口和文件名，返回后缀是否可用，无外部错误。
// C++ 支持随实现提交本地头文件。其他语言只允许入口的同类文件，避免扩展正则后接受任意脚本。
func acceptsLabFile(language, entry, name string) bool {
	if !labFilename.MatchString(name) {
		return false
	}
	if language == "cpp" && (strings.HasSuffix(name, ".hpp") || strings.HasSuffix(name, ".h")) {
		return true
	}
	_, ext, ok := strings.Cut(entry, ".")
	return ok && strings.HasSuffix(name, "."+ext)
}

// Validate 无参数，检查编程输入，返回首个不可保存或不可执行的条件。限制总字节数以约束快照大小与构建资源。
func (s LabSource) Validate() error {
	entry := LabEntry(s.Language)
	if entry == "" || len(s.Files) < 1 || len(s.Files) > 12 || len(s.Cases) < 1 || len(s.Cases) > 20 {
		return errors.New("请选择支持的语言，保留 1 至 12 个文件和 1 至 20 组用例")
	}
	if strings.TrimSpace(s.Title) == "" || utf8.RuneCountInString(s.Title) > 100 || len(s.Task) > 16384 {
		return errors.New("请填写不超过 100 字的标题，题目说明最多 16 KiB")
	}
	names := map[string]bool{}
	size := 0
	for _, file := range s.Files {
		// 大小写不同的文件在部分系统上会覆盖，禁止同名及路径分隔符。只允许当前语言的源文件。
		lower := strings.ToLower(file.Name)
		if !acceptsLabFile(s.Language, entry, file.Name) || names[lower] || strings.ContainsRune(file.Text, 0) {
			return errors.New("文件名须由英文字母开头，仅用字母、数字或下划线，扩展名须符合所选语言且不得重名")
		}
		names[lower] = true
		size += len(file.Text)
	}
	if s.Files[0].Name != entry {
		return errors.New("首个文件必须是 " + entry)
	}
	for _, c := range s.Cases {
		if len(c.Name) > 128 || len(c.Input) > 32768 || len(c.Expected) > 32768 {
			return errors.New("用例名称最多 128 字节，每组输入和预期各限 32 KiB")
		}
		size += len(c.Input) + len(c.Expected)
	}
	if size > 192<<10 {
		return errors.New("源码与用例合计不能超过 192 KiB")
	}
	return nil
}

// Digest 无参数，返回题目、语言、有序文件与全部用例的内容标识。结构只包含可编码值，不依赖本机时间与路径。
func (s LabSource) Digest() string {
	data, _ := json.Marshal(s)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Validate 无参数，核对单个版本的结构与验证摘要，返回损坏原因。父项归属另由 LabHeads 核对，以容忍乱序消息。
func (v LabRevision) Validate() error {
	if !labID.MatchString(v.ID) || !labID.MatchString(v.Project) || v.At <= 0 || v.Seq < 1 || len(v.Notes) > 16384 || len(v.Parents) > 128 || !slices.IsSorted(v.Parents) {
		return errors.New("实验版本编号、时间、评阅长度或父版本无效")
	}
	if (v.Seq == 1) != (v.Project == v.ID) || (v.Seq == 1) != (len(v.Parents) == 0) {
		return errors.New("实验根版本与项目不一致")
	}
	for i, id := range v.Parents {
		if !labID.MatchString(id) || id == v.ID || i > 0 && v.Parents[i-1] == id {
			return errors.New("父版本重复或无效")
		}
	}
	if err := v.Source.Validate(); err != nil {
		return err
	}
	if v.Work != nil {
		if err := v.Work.Validate(v.Source); err != nil {
			return err
		}
	}
	if e := v.Evidence; e != nil {
		if e.At <= 0 || e.At > v.At || e.Digest != v.Source.Digest() || e.Runner == "" || len(e.Runner) > 160 || e.Total != len(v.Source.Cases) || e.Passed < 0 || e.Passed > e.Total || !slices.Contains([]string{"passed", "failed", "compile", "runtime", "limit", "observed"}, e.Status) {
			return errors.New("运行摘要与实验版本不一致")
		}
		if e.Status == "passed" && (e.Passed != e.Total || slices.ContainsFunc(v.Source.Cases, func(c LabCase) bool { return !c.Check })) {
			return errors.New("未核对全部输出不能计为通过")
		}
	}
	return nil
}

// LabHeads 接收一个或多个项目的已知修订，返回按编号排序的末端、是否缺父及结构错误。
// 序号严格递增可排除环路。同步可暂缺父项，手动提交和整机恢复必须等待所有依赖齐备。
func LabHeads(rows []LabRevision) ([]string, bool, error) {
	all := map[string]LabRevision{}
	used := map[string]bool{}
	incomplete := false
	for _, v := range rows {
		if err := v.Validate(); err != nil {
			return nil, false, err
		}
		if _, ok := all[v.ID]; ok {
			return nil, false, errors.New("实验版本重复")
		}
		all[v.ID] = v
	}
	for _, v := range rows {
		depth := 0
		missing := false
		for _, id := range v.Parents {
			parent, ok := all[id]
			if !ok {
				missing = true
				incomplete = true
				continue
			}
			if parent.Project != v.Project || parent.Seq >= v.Seq || (parent.Work == nil) != (v.Work == nil) {
				return nil, false, errors.New("实验版本跨项目或次序错误")
			}
			depth = max(depth, parent.Seq)
			used[id] = true
		}
		if !missing && depth+1 != v.Seq {
			return nil, false, errors.New("实验版本号与上游不匹配")
		}
	}
	var heads []string
	for id := range all {
		if !used[id] {
			heads = append(heads, id)
		}
	}
	slices.Sort(heads)
	return heads, incomplete, nil
}

// NextLabRevision 接收当前项目历史、待保存版本与服务端时间，返回确认版本或并发冲突。不会替用户丢弃未查看的分支。
func NextLabRevision(rows []LabRevision, v LabRevision, now int64) (LabRevision, error) {
	heads, missing, err := LabHeads(rows)
	if err != nil {
		return v, err
	}
	if missing || !slices.Equal(v.Parents, heads) {
		return v, errors.New("实验版本已变化，请核对全部最新分支后再保存")
	}
	v.At = now
	v.Seq = 1
	for _, r := range rows {
		if r.Project != v.Project || (r.Work == nil) != (v.Work == nil) {
			return v, errors.New("实验归属已变化")
		}
		v.Seq = max(v.Seq, r.Seq+1)
	}
	return v, v.Validate()
}

// CheckLabOutput 接收当前用例与运行器标准输出，返回观察、正确或不匹配。只忽略平台换行差异与最后一个换行，保留有语义的空格。
func CheckLabOutput(c LabCase, actual string) string {
	if !c.Check {
		return "observed"
	}
	// normalize 接收输出文本，返回规范行尾，无错误。多余的空行仍计入差异。
	normalize := func(text string) string { return strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n") }
	if normalize(actual) == normalize(c.Expected) {
		return "passed"
	}
	return "failed"
}
