// 兼容旧同步记录，分离来源证明与实际合入。证明在凭据投影前核对，冲突候选只使用已按本机授权过滤的正文。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"strings"
	"unicode/utf8"

	"dashbord/modules/projects/domain/changes"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// portableKeyCollection 接收 name（string，已转大写的便携字段名），返回该字段是否按原样索引子项，不产生错误。
// 环境变量、检查项、资料及任务标识均可区分大小写。只有映射的直接键采用此规则，其值中的结构字段仍不能重复。
func portableKeyCollection(name string) bool {
	switch name {
	case "KNOWLEDGE", "BRIEF_TEMPLATES", "CHECKLIST", "DELIVERIES", "DEVELOPMENT", "DEPENDENCIES",
		"DEPENDENCY_OVERRIDES", "TASK_LINKS", "DECISIONS", "REFS", "BASE":
		return true
	}
	return false
}

// checkPortableFields 接收 kind（string，实体类型）和 raw（json.RawMessage，非墓碑正文），返回字段歧义错误或 nil。
// 同步、恢复及人工决议先核对原文，再计算字段差异。转成映射后重复键已被覆盖，结构解码又会合并同名对象。
// 仅在外部输入边界遍历，避免在每次读取本机任务时反复扫描。旧账号及部署消息由各自所有者解释。
func checkPortableFields(kind string, raw json.RawMessage) error {
	switch kind {
	case "deployment", "deploy_environment", "git_account":
		return nil
	}
	raw = bytes.TrimSpace(raw)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if len(raw) == 0 || raw[0] != '{' || !utf8.Valid(raw) || !uniqueProjectFields(decoder, 0, portableFields) {
		return errors.New("项目记录格式无效或字段重复")
	}
	// 只允许一个完整对象，避免前一个值通过校验而后续值参与另一条解码路径。
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("项目记录包含多余内容")
	}
	return nil
}

// decodePortable 接收 raw（原始消息）和 dst（项目所有者的便携记录或清理基线指针），返回兼容性或格式错误。
// 旧消息允许省略可选字段。出现未知字段时必须停在原游标，不能在下一次导出或恢复后丢失嵌套内容。
// 提示不包含解析器给出的字段名和原始值，避免带出未授权内容。
func decodePortable(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || dec.Decode(dst) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("项目记录格式无效或包含未知字段，请升级后再同步或恢复")
	}
	return nil
}

// legacyPatch 仅保留来源是否显式提供可编辑文本。空映射代表没有可自动接受的字段，nil 表示正常协议。
type legacyPatch map[string]bool

// legacyInput 以 rec（原始远端记录）、base（可选本机账本）识别无版本或沿用旧摘要的消息。
// 返回候选文本字段及解码错误。全新记录允许建立第一份基线，已经采用字段协议的实体不能退回整条覆盖。
func legacyInput(rec syncer.ChangeRecord, base *wbstore.SyncState) (legacyPatch, error) {
	if err := checkLedgerVersion(rec.EntityType, base); err != nil {
		return nil, err
	}
	// 重新接入时账本可能为空，但本机项目已分组。先在脱敏前识别旧格式，事务读到当前项目后再决定是否需要保护。
	if rec.Deleted || (base == nil && rec.EntityType != "project" && rec.EntityType != "task" && rec.EntityType != "milestone") || (base != nil && base.Deleted) || len(changes.Groups(rec.EntityType)) == 0 {
		return nil, nil
	}
	// 旧内核可能沿用上次字段元数据。必须绑定当前原文，包括发送端的凭据范围，不能只识别版本号。
	declared := rec.FieldHLCs["record"]
	if declared != "" && declared == rec.Hash && rec.FieldHLCs["v"] == projectFieldVersion {
		hash, err := syncer.CanonicalHash(rec.Payload)
		if err != nil {
			return nil, err
		}
		if hash == declared {
			view, err := splitFields(rec)
			if err != nil {
				return nil, err
			}
			if matchesFields(rec, view) {
				return nil, nil
			}
		}
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(rec.Payload, &source) != nil || source == nil {
		return nil, errors.New("旧版同步正文格式无效")
	}
	fields := legacyPatch{}
	for _, group := range changes.Groups(rec.EntityType) {
		if !group.Editable() {
			continue
		}
		raw := source[group.Name]
		var value string
		if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, &value) == nil {
			fields[group.Name] = group.Name == "description" || strings.TrimSpace(value) != ""
		}
	}
	return fields, nil
}

// matchesFields 接收 rec（来源记录）和 view（同一记录拆出的字段），返回全部组摘要是否匹配，无错误。
// 只证明来源按当前格式编码，编辑先后仍由账本和因果前序决定。
func matchesFields(rec syncer.ChangeRecord, view fieldView) bool {
	if !validFields(rec.FieldHLCs, rec.EntityType, rec.Hash, view.mode) {
		return false
	}
	for key, hash := range view.hashes {
		if rec.FieldHLCs["h:"+key] != hash {
			return false
		}
	}
	return true
}

// mergeLegacy 接收输入字段范围、两端已过滤的记录、远端投影、现有字段账本、同步选项、标题和回执指针。
// 返回保留当前身份及受保护字段的正文，或编码、归属错误。不修改原消息和账本，在调用方业务事务内执行。
// 缺失字段只在完整候选中反映差异，不能直接清空现有数据；两份候选都包含已确认无冲突的文本更新。
func (patch legacyPatch) mergeLegacy(local, remote syncer.ChangeRecord, right fieldView, base *wbstore.SyncState, opts syncer.ApplyOpts, label string, res *syncer.ApplyResult) (json.RawMessage, error) {
	left, err := splitFields(local)
	if err != nil {
		return nil, err
	}
	if string(left.values["project_id"]) != string(right.values["project_id"]) {
		return nil, errors.New("旧端记录的项目归属发生变化，请核对来源")
	}
	// 首次升级时账本可能还没有分组摘要。只有当前整条记录等于原基线时才能把它当成比较依据。
	// 本机只有正文而无账本时不能虚构共同祖先。允许生成争议候选，但禁止自动接受旧名称或清空原组。
	if base == nil {
		base = &wbstore.SyncState{}
	}
	sameParent := base.BaseHLC != "" && remote.BaseHLC == base.BaseHLC
	hasGroups := validFields(base.FieldHLCs, local.EntityType, base.BaseHash, left.mode)
	sameParent = sameParent && (hasGroups || local.Hash == base.BaseHash)
	merged := maps.Clone(left.values)
	if local.EntityType == "task" {
		if err := mergeTaskRelations(local.Payload, remote.Payload, merged); err != nil {
			return nil, err
		}
	}
	var pending []string
	var disputed []changes.Group
	for _, group := range changes.Groups(local.EntityType) {
		key := group.Name
		// 资料关联与交接模板具有独立版本，项目写入前统一合并两端，禁止作为互斥正文交给用户二选一。
		if local.EntityType == "project" && key == "knowledge" {
			continue
		}
		if local.EntityType == "task" && (key == "issue" || key == "development" || key == "dependencies" || key == "dependency_overrides") {
			continue
		}
		// 旧客户端未发送的任务明细与组引用不能视为清除。新端显式移除由字段时钟或检查项版本证明。
		if local.EntityType == "task" && (key == "plan_span" || key == "issue_labels" || key == "iteration_id" || key == "parent_task_id" || key == "source_todo" || key == "timing" || key == "estimate" || key == "acceptance" || key == "checklist" || key == "blocked" || key == "waiting") && right.values[key] == nil {
			continue
		}
		// 旧版不认识权重，也不区分取消与交付完成。只有真实重开才能清除旧的结束原因。
		if local.EntityType == "milestone" && key == "weight" && right.values[key] == nil {
			continue
		}
		if local.EntityType == "task" && key == "workflow" && right.values["end_reason"] == nil && left.values["end_reason"] != nil && bytes.Equal(left.values["status"], right.values["status"]) {
			right.values["end_reason"] = left.values["end_reason"]
		}
		if key == "membership" && right.values["group_id"] == nil ||
			key == "stage" && right.values["stage"] == nil ||
			key == "ai_policy" && right.values[key] == nil ||
			key == "columns" && right.values["columns"] == nil ||
			key == "task_type" && (right.values[key] == nil || string(right.values[key]) == "null" || string(right.values[key]) == `""`) {
			continue
		}
		// 旧端即使没有改过状态，也会漏掉列和重开信息。兼容状态相同才补回原列，异列移动需用户确认。
		if local.EntityType == "task" && key == "workflow" && right.values["column_id"] == nil && bytes.Equal(left.values["status"], right.values["status"]) {
			same := true
			for _, field := range []string{"column_id", "return_column_id", "return_semantic"} {
				if value, ok := left.values[field]; ok {
					right.values[field] = value
				}
			}
			for _, field := range group.Fields {
				if !bytes.Equal(left.values[field], right.values[field]) {
					same = false
					break
				}
			}
			if same {
				continue
			}
		}
		if left.hashes[key] == right.hashes[key] {
			continue
		}
		// 未提供的文本字段没有编辑语义，不能在冲突中心伪造成一次清空操作。
		if group.Editable() && !patch[key] {
			continue
		}
		before := base.FieldHLCs["h:"+key]
		if !hasGroups {
			before = left.hashes[key]
		}
		if sameParent && right.hashes[key] == before {
			continue
		}
		if group.LegacyText(patch[key], sameParent, left.hashes[key] == before) {
			copyGroup(merged, right.values, group)
			continue
		}
		// 旧时钟不能证明放宽策略是有意操作。明确的禁用先行生效，保留冲突供复核。
		if key == "ai_policy" && string(right.values[key]) == `"disabled"` {
			copyGroup(merged, right.values, group)
		}
		disputed = append(disputed, group)
		pending = append(pending, fieldTitles[key])
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	res.Conflict = nil
	if len(disputed) > 0 {
		// 不把两种授权范围下的凭据混成一份候选。整条对照仍允许从设置入口明确选择。
		kind := "field_conflict"
		other := remote.Payload
		if left.mode == right.mode {
			candidate := maps.Clone(merged)
			for _, group := range disputed {
				copyGroup(candidate, right.values, group)
			}
			other, err = json.Marshal(candidate)
			if err != nil {
				return nil, err
			}
		} else {
			kind = "edit_conflict"
			// 两端凭据范围不同只能整条核对。旧端不认识的阶段和分组不可当作主动清空。
			if local.EntityType == "project" {
				candidate := maps.Clone(right.values)
				for _, field := range []string{"group_id", "stage", "columns", "ai_policy"} {
					if candidate[field] == nil && left.values[field] != nil {
						candidate[field] = left.values[field]
					}
				}
				other, err = json.Marshal(candidate)
				if err != nil {
					return nil, err
				}
			}
		}
		res.Conflict = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModProjects, EntityType: local.EntityType, EntityID: local.EntityID, Kind: kind, Winner: "local", Label: label,
			LocalPayload: raw, RemotePayload: other, LocalHLC: syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), RemoteHLC: remote.HLC, RemoteDeviceName: remote.DeviceName,
		})
		res.Conflict.Summary = "来源设备缺少有效字段版本，已保留本机值。请升级后核对" + strings.Join(pending, "、")
	}
	return raw, nil
}

// outdatedRemoval 接收 rec（旧删除消息）和 base（本机基线），返回是否缺少当前对象的直接删除依据，无异常。
// 新版永久清理先走独立删除基线。历史墓碑没有字段摘要，升级后至少要能定位到相同前序，离线编辑仍由内核保护。
func outdatedRemoval(rec syncer.ChangeRecord, base *wbstore.SyncState) bool {
	return rec.Deleted && base != nil && !base.Deleted && base.FieldHLCs["v"] == projectFieldVersion && (rec.BaseHLC == "" || rec.BaseHLC != base.BaseHLC)
}
