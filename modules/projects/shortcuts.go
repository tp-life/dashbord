// 每个项目快捷键以动作标识为独立偏好实体，避免两台设备分别调整不同动作时整份覆盖。
package projects

import (
	"encoding/json"
	"errors"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/projects/domain/shortcuts"
)

const shortcutEntity = "projects_shortcut"

var errShortcutPending = errors.New("快捷键已保存到本机，请重试同步登记")

// shortcutBinding 仅在本机界面携带版本。Key 为空表示用户已停用，和未设置覆盖值不同。
type shortcutBinding struct {
	shortcuts.Action
	Key string `json:"key"`
}

// shortcutSet 是一次查询返回的完整编辑基线。已恢复默认的动作也保留本机版本，阻止迟到表单覆盖下一次修改。
type shortcutSet struct {
	Items     []shortcutBinding `json:"items"`
	Revisions map[string]string `json:"revisions"`
	Pending   bool              `json:"pending"`
}

// shortcutPayload 只携带动作和键位。解码时必须区分显式空字符串与缺失字段。
type shortcutPayload struct {
	Schema int    `json:"schema"`
	Action string `json:"action"`
	Key    string `json:"key"`
}

// shortcutGroup 使用独立表和偏好身份，只有本地代码能指定读写目标。
var shortcutGroup = optionGroup{"projects_shortcuts", shortcutEntity, errShortcutPending, shortcuts.ErrChanged}

// shortcutRows 接收 q（数据库或事务），返回生效键位和读取错误。按域定义的顺序填充缺省值，显式空值仍为停用。
func shortcutRows(q optionReader) (shortcutSet, error) {
	rows, err := shortcutGroup.read(q)
	if err != nil {
		return shortcutSet{}, err
	}
	out := shortcutSet{Revisions: rows.revisions, Pending: rows.pending}
	for id, key := range rows.values {
		if !shortcuts.Valid(id, key) {
			return out, shortcuts.ErrInvalid
		}
	}
	for _, a := range shortcuts.Actions() {
		key, ok := rows.values[a.ID]
		if !ok {
			key = a.Default
		}
		out.Items = append(out.Items, shortcutBinding{a, key})
	}
	return out, nil
}

// saveShortcuts 接收 keys（完整键位）和 expected（编辑版本），返回校验、版本或存储错误。回到默认值时删除覆盖。
func (s *Store) saveShortcuts(keys, expected map[string]string) error {
	if err := shortcuts.Validate(keys); err != nil {
		return err
	}
	overrides := map[string]string{}
	for _, a := range shortcuts.Actions() {
		if keys[a.ID] != a.Default {
			overrides[a.ID] = keys[a.ID]
		}
	}
	return s.saveOptions(shortcutGroup, overrides, expected)
}

// recoverShortcuts 无参数，返回键位补登记错误，不能影响显示偏好的独立恢复。
func (s *Store) recoverShortcuts() error { return s.recoverOptions(shortcutGroup) }

// exportShortcuts 接收导出选项（不含凭据），返回按稳定顺序排列的覆盖值。待补登时阻止生成不完整备份。
func (s *Store) exportShortcuts(_ syncer.ExportOpts) ([]syncer.PrefEntity, error) {
	set, err := shortcutRows(s.db)
	if err != nil {
		return nil, err
	}
	if set.Pending {
		return nil, errShortcutPending
	}
	var items []syncer.PrefEntity
	for _, item := range set.Items {
		if item.Key == item.Default {
			continue
		}
		items = append(items, syncer.PrefEntity{ID: item.ID, Label: item.Label, Payload: shortcutPayload{1, item.ID, item.Key}})
	}
	return items, nil
}

// receiveShortcut 接收 id（稳定动作身份）及 key（覆盖键，nil 为删除），返回协议、待办或写入错误。
// 远端与备份只改一项，不执行动作、不登记出站。不同动作离线占用同一键时保留双方事实，由界面暂停冲突键。
func (s *Store) receiveShortcut(id string, key *string) error {
	a, ok := shortcuts.Lookup(id)
	if !ok || key != nil && (!shortcuts.Valid(id, *key) || *key == a.Default) {
		return shortcuts.ErrInvalid
	}
	return s.receiveOption(shortcutGroup, id, key)
}

// applyShortcut 接收 id（动作）、raw（偏好正文）和应用选项，返回协议或保存错误。缺键不等同于停用。
func (s *Store) applyShortcut(id string, raw json.RawMessage, _ syncer.ApplyOpts) error {
	var item struct {
		Schema int     `json:"schema"`
		Action string  `json:"action"`
		Key    *string `json:"key"`
	}
	if len(raw) > 512 || decodePortable(raw, &item) != nil || item.Schema != 1 || item.Action != id || item.Key == nil {
		return shortcuts.ErrInvalid
	}
	return s.receiveShortcut(id, item.Key)
}

// removeShortcut 接收 id（已删除的覆盖身份），返回恢复默认的错误，不影响其他动作。
func (s *Store) removeShortcut(id string) error { return s.receiveShortcut(id, nil) }

// shortcutLabel 接收 raw（远端偏好），返回冲突中心的本地动作名称。未知内容不回显，不抛出异常。
func shortcutLabel(raw json.RawMessage) string {
	var item shortcutPayload
	if decodePortable(raw, &item) == nil {
		if a, ok := shortcuts.Lookup(item.Action); ok {
			return "项目快捷键 · " + a.Label
		}
	}
	return "项目快捷键"
}
