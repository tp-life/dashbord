// 部署环境属于项目下的交付配置。风险与显示名解耦，实例只引用稳定标识，环境未到达时不得猜测风险。
package delivery

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Environment 表示一项便携环境定义。Builtin 非空时固定为初始风险，更名不能把生产降为测试。
type Environment struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Risk      string `json:"risk"`
	Builtin   string `json:"builtin,omitempty"`
}

// DefaultEnvironments 接收 project（项目标识），返回四个不带存储键的默认定义，无错误。
// 默认项在读取时派生，防止启动或同步恢复凭空创建用户变更。
func DefaultEnvironments(project string) []Environment {
	return []Environment{
		{ProjectID: project, Name: "开发", Risk: "development", Builtin: "development"},
		{ProjectID: project, Name: "测试", Risk: "test", Builtin: "test"},
		{ProjectID: project, Name: "预发", Risk: "staging", Builtin: "staging"},
		{ProjectID: project, Name: "生产", Risk: "production", Builtin: "production"},
	}
}

// Validate 无参数，返回标识、名称或风险错误。未知风险不允许写入，自定义环境也必须明确选择类别。
func (e Environment) Validate() error {
	if e.ID == "" || e.ProjectID == "" || strings.TrimSpace(e.ProjectID) != e.ProjectID {
		return errors.New("环境缺少项目或稳定标识")
	}
	if e.Name == "" || strings.TrimSpace(e.Name) != e.Name || !utf8.ValidString(e.Name) || utf8.RuneCountInString(e.Name) > 48 || strings.IndexFunc(e.Name, unicode.IsControl) >= 0 {
		return errors.New("请输入 1 至 48 字的环境名称，不含控制字符")
	}
	switch e.Risk {
	case "development", "test", "staging", "production":
	default:
		return errors.New("请明确选择开发、测试、预发或生产风险")
	}
	if e.Builtin != "" && e.Builtin != e.Risk {
		return errors.New("内置环境不可变更风险级别")
	}
	return nil
}

// RequiresConfirmation 无参数，返回是否必须人工确认，无错误。零值、悬空引用及未知类别一律按人工处理。
// 开发与测试也只具备申请条件自动的资格，此判断本身不提供执行权限。
func (e Environment) RequiresConfirmation() bool {
	return e.Validate() != nil || e.Risk != "development" && e.Risk != "test"
}
