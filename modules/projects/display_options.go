// 项目功能预设及入口覆盖。每项独立参与偏好同步，恢复和远端合入不校验设备是否安装了对应功能，也不发起装配。
package projects

import (
	"encoding/json"
	"errors"

	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/projects/domain/presentation"
)

const displayEntity = "projects_display_option"

var errDisplayPending = errors.New("显示设置已保存到本机，请重试同步登记")
var displayGroup = optionGroup{"projects_display_options", displayEntity, errDisplayPending, presentation.ErrChanged}

// displaySettings 返回完整生效配置与可选项。目录和版本是本机编辑辅助数据，不作为同步载荷。
type displaySettings struct {
	Features  []presentation.Feature `json:"features"`
	Values    map[string]string      `json:"values"`
	Revisions map[string]string      `json:"revisions"`
	Pending   bool                   `json:"pending"`
}

// displayPayload 只包含单一偏好，不允许指定用户、机器、模块开关或执行目标。
type displayPayload struct {
	Schema int    `json:"schema"`
	ID     string `json:"id"`
	Value  string `json:"value"`
}

// displayOptions 无参数，返回当前完整配置和查询或格式错误。初次打开不写默认值，避免新设备覆盖已同步的配置。
func (s *Store) displayOptions() (displaySettings, error) {
	rows, err := displayGroup.read(s.db)
	if err != nil {
		return displaySettings{}, err
	}
	out := displaySettings{Features: presentation.Features(), Values: rows.values, Revisions: rows.revisions, Pending: rows.pending}
	if _, exists := out.Values["preset"]; !exists {
		out.Values["preset"] = presentation.Full
	}
	for _, f := range out.Features {
		if _, exists := out.Values[f.ID]; !exists {
			out.Values[f.ID] = presentation.Inherit
		}
	}
	return out, presentation.Validate(out.Values)
}

// saveDisplay 接收 values（预设与全部覆盖）和 expected（打开时版本），返回格式、并发或存储错误。
// 显式显示与隐藏即使恰好匹配当前预设也要保留，用户切换预设时这些入口仍需遵循个人选择。
func (s *Store) saveDisplay(values, expected map[string]string) error {
	if err := presentation.Validate(values); err != nil {
		return err
	}
	overrides := map[string]string{}
	for id, value := range values {
		if initial, _ := presentation.Default(id); value != initial {
			overrides[id] = value
		}
	}
	return s.saveOptions(displayGroup, overrides, expected)
}

// exportDisplay 接收导出选项，返回稳定排序的偏好或读取错误。未登记完成前不允许导出缺项的备份。
func (s *Store) exportDisplay(_ syncer.ExportOpts) ([]syncer.PrefEntity, error) {
	set, err := s.displayOptions()
	if err != nil {
		return nil, err
	}
	if set.Pending {
		return nil, errDisplayPending
	}
	ids := []string{"preset"}
	for _, feature := range set.Features {
		ids = append(ids, feature.ID)
	}
	var out []syncer.PrefEntity
	for _, id := range ids {
		value := set.Values[id]
		if initial, _ := presentation.Default(id); value == initial {
			continue
		}
		out = append(out, syncer.PrefEntity{ID: id, Label: presentation.Label(id), Payload: displayPayload{1, id, value}})
	}
	return out, nil
}

// applyDisplay 接收 id（稳定身份）、raw（单项正文）和合入选项，返回格式、登记或存储错误。删除只能走墓碑路径。
func (s *Store) applyDisplay(id string, raw json.RawMessage, _ syncer.ApplyOpts) error {
	var item displayPayload
	initial, known := presentation.Default(id)
	if !known || len(raw) > 512 || decodePortable(raw, &item) != nil || item.Schema != 1 || item.ID != id || !presentation.Valid(id, item.Value) || item.Value == initial {
		return presentation.ErrInvalid
	}
	return s.receiveOption(displayGroup, id, &item.Value)
}

// removeDisplay 接收 id（已删除的覆盖项），返回身份或持久化错误。只让对应入口回到默认，其他偏好不动。
func (s *Store) removeDisplay(id string) error {
	if _, ok := presentation.Default(id); !ok {
		return presentation.ErrInvalid
	}
	return s.receiveOption(displayGroup, id, nil)
}

// displayLabel 接收 raw（远端记录），返回固定本地名称，无法识别时使用通用说明，无异常。
func displayLabel(raw json.RawMessage) string {
	var item displayPayload
	if decodePortable(raw, &item) == nil {
		return presentation.Label(item.ID)
	}
	return "项目显示设置"
}
