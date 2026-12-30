// 可复用运行配置只保存可移植的执行意图。版本、并发分支与删除决定均独立于设备授权和进程回执。
package script

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Profile 是一个短任务或托管服务的定义。参数逐项传递，环境只保存所需的变量名。
type Profile struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Program string   `json:"program"`
	Args    []string `json:"args,omitempty"`
	Dir     string   `json:"dir"`
	Env     []string `json:"env,omitempty"`
	Port    int      `json:"port,omitempty"`
	Files   []string `json:"files,omitempty"`
	Timeout int      `json:"timeout,omitempty"`
	Success []int    `json:"success,omitempty"`
	Pattern string   `json:"pattern,omitempty"`
	// 可移植别名只保存变量名称，不保存真实取值。无别名时保持旧版本的序列化与摘要。
	Refs map[string]string `json:"refs,omitempty"`
}

// Revision 以 ProfileID 保持业务身份。每次修改生成新版本，父版本标识可跨设备乱序到达。
// 空定义代表移除决定，仍需保留旧版本以便手动恢复并识别离线修改。
type Revision struct {
	ProjectID  string    `json:"project_id"`
	ProfileID  string    `json:"profile_id,omitempty"`
	WorkflowID string    `json:"workflow_id,omitempty"`
	Flow       *Workflow `json:"workflow,omitempty"`
	Parents    []string  `json:"parents,omitempty"`
	Definition *Profile  `json:"definition"`
}

var profileKey = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var revisionKey = regexp.MustCompile(`^[a-f0-9]{64}$`)
var programName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._+-]{0,127}$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,126}$`)
var machinePath = regexp.MustCompile(`(?:^|[=:\s,])(?:/|~[/\\]|[a-zA-Z]:[/\\]|\\\\)`)

// portableText 接收 s（便携文本）、limit（字节上限），返回是否能安全展示、传输，不抛错。
// 排除控制字符和双向格式符，避免审核页面上的命令顺序与实际参数相反。
func portableText(s string, limit int) bool {
	if len(s) > limit || machinePath.MatchString(strings.ReplaceAll(s, "://", "_")) || HasInlineCredential(s) {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return false
		}
	}
	return true
}

// portableRelative 接收 s（相对路径），返回是否为规范的项目内路径，无错误。物理路径边界在运行设备再次检查。
func portableRelative(s string) bool {
	return s != "" && portableText(s, 512) && !strings.ContainsAny(s, "\\:") && path.Clean(s) == s && s != ".." && !strings.HasPrefix(s, "../")
}

// Validate 无参数，返回定义校验错误。服务交接不能携带宿主端口不支持的短任务策略，避免悄悄丢弃用户约束。
func (p Profile) Validate() error {
	if strings.TrimSpace(p.Name) == "" || !portableText(p.Name, 128) || !programName.MatchString(p.Program) || HasInlineCredential(p.Program) || !portableRelative(p.Dir) {
		return errors.New("请填写名称、可执行程序名和项目内相对工作目录")
	}
	if len(p.Args) > 128 || len(p.Env) > 64 || len(p.Files) > 32 || p.Port != 0 && (p.Port < 1024 || p.Port > 65535) {
		return errors.New("参数、变量、前置文件过多或端口无效")
	}
	for _, arg := range p.Args {
		if !portableText(arg, 2048) {
			return errors.New("参数不能包含本机绝对路径、控制字符或明文凭据")
		}
	}
	if HasInlineCredential(strings.Join(p.Args, " ")) {
		return errors.New("请通过环境变量引用凭据")
	}
	seen := map[string]bool{}
	for _, name := range p.Env {
		if !envName.MatchString(name) || seen[name] || name == "PORT" && p.Port != 0 {
			return errors.New("变量名称无效、重复或与指定端口冲突")
		}
		seen[name] = true
	}
	for key, ref := range p.Refs {
		if !seen[key] || !envName.MatchString(ref) || key == ref || HasInlineCredential(ref) {
			return errors.New("变量引用必须指向不同的有效名称，不能包含凭据值")
		}
	}
	for _, file := range p.Files {
		if file == "." || !portableRelative(file) {
			return errors.New("前置文件必须相对工作目录填写")
		}
	}
	switch p.Kind {
	case "service":
		if p.Timeout != 0 || len(p.Success) != 0 || p.Pattern != "" || len(p.Env) != 0 {
			return errors.New("常驻服务请在本机服务编辑器设置变量与运行策略")
		}
	case "task":
		if p.Timeout < 1 || p.Timeout > 86400 || len(p.Success) == 0 || len(p.Success) > 32 {
			return errors.New("任务超时应为 1 到 86400 秒，至少指定一个成功退出码")
		}
		for _, code := range p.Success {
			if code < 0 || code > 255 {
				return errors.New("退出码应在 0 到 255 之间")
			}
		}
		if p.Pattern != "" {
			if len(p.Env) > 0 {
				return errors.New("引用变量的任务隐藏输出，请移除输出匹配规则")
			}
			if !portableText(p.Pattern, 256) {
				return errors.New("输出匹配规则过长或包含本机数据")
			}
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return errors.New("输出匹配正则表达式无效")
			}
		}
	default:
		return errors.New("未知运行方式")
	}
	return nil
}

// ID 无参数，返回带协议前缀的确定性内容标识。结构仅含 JSON 基础类型，编码无错误。
// 同一批父版本上的相同修改自然收敛，不同修改以独立标识保留，执行权不会随定义复制。
func (r Revision) ID() string {
	data, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("projects."+r.Kind()+".v1\x00"), data...)))
}

// Validate 无参数，返回版本格式或定义错误。未收到父记录时仍可保存该版本，父引用仅能遮蔽同一配置的历史。
func (r Revision) Validate() error {
	if r.ProjectID == "" || len(r.ProjectID) > 256 || !profileKey.MatchString(r.Key()) || len(r.Parents) > 256 {
		return errors.New("运行配置标识或父版本数量无效")
	}
	for i, key := range r.Parents {
		if !revisionKey.MatchString(key) || i > 0 && key <= r.Parents[i-1] {
			return errors.New("父版本需要按标识升序且不能重复")
		}
	}
	if r.WorkflowID != "" {
		if r.ProfileID != "" || r.Definition != nil {
			return errors.New("工作流与运行配置身份不能混用")
		}
		if r.Flow != nil {
			_, err := r.Flow.Layers(nil)
			return err
		}
	} else if r.Flow != nil {
		return errors.New("缺少工作流标识")
	}
	if r.Definition == nil {
		if len(r.Parents) == 0 {
			return errors.New("不能删除未创建的配置")
		}
		return nil
	}
	return r.Definition.Validate()
}

// Kind 无参数，返回独立同步类型，无错误。旧运行配置的编码及其内容标识保持不变。
func (r Revision) Kind() string {
	if r.WorkflowID != "" {
		return "workflow"
	}
	return "run_profile"
}

// Key 无参数，返回所属定义的稳定标识，无错误。调用方应先通过 Validate 排除双重身份。
func (r Revision) Key() string {
	if r.WorkflowID != "" {
		return r.WorkflowID
	}
	return r.ProfileID
}

// Heads 接收 revisions（同一项目同一配置的全部版本），返回按标识排序的当前版本，无错误。
// 不使用设备时钟覆盖离线修改。存在多个头版本时，必须先核对全部分支才能再次运行或保存。
func Heads(revisions []Revision) []string {
	live := map[string]bool{}
	for _, r := range revisions {
		live[r.ID()] = true
	}
	for _, r := range revisions {
		for _, parent := range r.Parents {
			delete(live, parent)
		}
	}
	out := make([]string, 0, len(live))
	for key := range live {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}
