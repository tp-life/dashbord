// Package organization 管理项目组名称和生命周期。成员归属保存在项目侧，组不持有仓库、项目内容或成员副本。
package organization

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dashbord/modules/projects/domain/lifecycle"
)

// Group 是独立于项目的归类聚合。标识由仓储键提供，解散和恢复都不需要重写项目集合。
type Group struct {
	Name string           `json:"name"`
	Life *lifecycle.State `json:"lifecycle,omitempty"`
}

var ErrName = errors.New("项目组名称须为 1 到 80 个字符，不能含控制字符")
var ErrTarget = errors.New("项目组已解散或不可用，请刷新后重新选择")

// Validate 无参数，返回名称或生命周期错误。远端和备份必须使用规范名称，防止解码后反复改变摘要。
func (g Group) Validate() error {
	if g.Name == "" || strings.TrimSpace(g.Name) != g.Name || !utf8.ValidString(g.Name) ||
		utf8.RuneCountInString(g.Name) > 80 || strings.IndexFunc(g.Name, unicode.IsControl) >= 0 {
		return ErrName
	}
	return g.Life.Validate()
}

// Active 无参数，返回该组能否接收项目。已恢复的组仍留有批次，不能仅凭生命周期非空判定解散。
func (g Group) Active() bool {
	return g.Life == nil || g.Life.RecycledAt == nil
}

// Change 接收 action（操作名）、name（新名称）、batch（新建或已确认的批次）与 now（当前时间），
// 返回新的组值或操作、名称和批次错误。解散仅让当前归属失效，恢复时不回放历史成员清单。
func (g Group) Change(action, name, batch string, now time.Time) (Group, error) {
	var err error
	switch action {
	case "create", "rename":
		if !g.Active() || (action == "create") != (g.Name == "") {
			return Group{}, lifecycle.ErrChanged
		}
		g.Name = strings.TrimSpace(name)
	case "dissolve":
		g.Life, err = g.Life.Recycle(batch, now)
	case "restore":
		g.Life, err = g.Life.Restore(batch)
	default:
		return Group{}, lifecycle.ErrInvalid
	}
	if err != nil {
		return Group{}, err
	}
	return g, g.Validate()
}
