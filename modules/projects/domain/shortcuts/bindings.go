// 项目键位只描述导航、聚焦和打开面板，不包含命令文本、执行目标或授权。
package shortcuts

import "errors"

var (
	ErrInvalid  = errors.New("快捷键只支持单个英文字母、/、? 或停用")
	ErrConflict = errors.New("同一键不能分配给多个动作")
	ErrChanged  = errors.New("快捷键已在其他页面或设备修改，请重新读取后调整")
)

// Action 的 ID 是跨设备的稳定身份。默认键仅在没有覆盖值时使用，空覆盖明确表示停用。
type Action struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Default string `json:"default_key"`
}

// Actions 无参数，返回独立的有序动作定义，无异常。宿主命令面板、原生确认和关闭不由项目截获。
func Actions() []Action {
	return []Action{
		{"search", "页内搜索", "/"},
		{"task", "新建任务", "n"},
		{"switch", "快速切换项目", "p"},
		{"changes", "查看 Git 改动", "g"},
		{"branches", "查看分支", "b"},
		{"scripts", "选择运行配置", "r"},
		{"next", "下一项", "j"},
		{"previous", "上一项", "k"},
		{"help", "快捷键帮助", "?"},
	}
}

// Lookup 接收 id（动作标识），返回可靠的本地定义和是否存在。未知远端动作不可转成导航地址。
func Lookup(id string) (Action, bool) {
	for _, a := range Actions() {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}

// Valid 接收 id（动作）和 key（规范化的单键或空字符串），返回是否可存储，无异常。
// 不接收组合键、数字和控制字符，避免和宿主、浏览器或系统快捷键竞争。
func Valid(id, key string) bool {
	_, ok := Lookup(id)
	return ok && (key == "" || key == "/" || key == "?" || len(key) == 1 && key[0] >= 'a' && key[0] <= 'z')
}

// Validate 接收 keys（按动作标识索引的完整有效键位），返回缺项、未知动作或重复占用错误。
// 本地一次提交可直接交换两个键。双端分别改键产生的碰撞由展示层停用，允许用户一次消解。
func Validate(keys map[string]string) error {
	if len(keys) != len(Actions()) {
		return ErrInvalid
	}
	used := map[string]bool{}
	for id, key := range keys {
		if !Valid(id, key) {
			return ErrInvalid
		}
		if key == "" {
			continue
		}
		if used[key] {
			return ErrConflict
		}
		used[key] = true
	}
	return nil
}
