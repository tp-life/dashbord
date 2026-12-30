// 项目字段基线复用工作台同步账本。元数据只描述当前可导出的字段组，生命周期仍由项目原有规则独立处理。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/changes"
	"dashbord/modules/projects/domain/requirement"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// 字段协议不改变业务正文格式。未知版本不允许降级到整条覆盖，避免旧客户端默默截断新增的业务字段。
const projectFieldVersion = "projects/1"

// checkFieldVersion 接收 row（同步或恢复记录），返回不支持的字段协议错误。无版本的旧记录仍按旧规则解析。
func checkFieldVersion(row syncer.ChangeRecord) error {
	if len(changes.Groups(row.EntityType)) == 0 {
		return nil
	}
	if version := row.FieldHLCs["v"]; version != "" && version != projectFieldVersion {
		return errors.New("无法识别项目字段版本，请升级后重试")
	}
	return nil
}

// checkLedgerVersion 接收 kind（记录类型）和 base（可选本机基线），返回版本不兼容错误。
// 读入旧库允许回填缺省版本，禁止在降级后把未知的新字段协议覆盖成当前版本。
func checkLedgerVersion(kind string, base *wbstore.SyncState) error {
	if base == nil {
		return nil
	}
	return checkFieldVersion(syncer.ChangeRecord{EntityType: kind, FieldHLCs: base.FieldHLCs})
}

// fieldView 保存当前规范投影与字段组摘要。其余不可变字段需要完全相同，才能安全地对两个版本做局部合并。
type fieldView struct {
	values map[string]json.RawMessage
	hashes map[string]string
	fixed  string
	mode   string
}

// splitFields 接收 row（已按本次凭据权限编码的记录），返回可比较的分组或解析、摘要错误。
// 保留缺失字段与显式清空的区别。回收批次不进入字段组，避免按正文的时间戳覆盖独立的回收代数。
func splitFields(row syncer.ChangeRecord) (fieldView, error) {
	var view fieldView
	if err := json.Unmarshal(row.Payload, &view.values); err != nil || view.values == nil {
		return view, errors.New("项目字段投影无效")
	}
	view.mode = "public"
	if row.EntityType == "project" && string(view.values["has_secrets"]) == "true" {
		view.mode = "credentials"
	}
	view.hashes = map[string]string{}
	rest := make(map[string]json.RawMessage, len(view.values))
	for k, v := range view.values {
		rest[k] = v
	}
	delete(rest, "recycle")
	delete(rest, "lifecycle")
	for _, group := range changes.Groups(row.EntityType) {
		part := make(map[string]json.RawMessage, len(group.Fields))
		for _, key := range group.Fields {
			if v, ok := view.values[key]; ok {
				part[key] = v
			}
			delete(rest, key)
		}
		hash, err := syncer.CanonicalHash(part)
		if err != nil {
			return view, err
		}
		view.hashes[group.Name] = hash
	}
	var err error
	view.fixed, err = syncer.CanonicalHash(rest)
	return view, err
}

// validFields 接收 meta（同步账本元数据）、kind、hash、mode（类型、当前完整摘要与授权范围），返回是否完整，无错误。
// 旧内核可能把上一条记录的字段时钟原样传给新版本。必须先核对内容绑定，授权切换时也不能沿用旧字段摘要。
func validFields(meta map[string]string, kind, hash, mode string) bool {
	if hash == "" || meta["v"] != projectFieldVersion || meta["record"] != hash || meta["mode"] != mode {
		return false
	}
	for _, group := range changes.Groups(kind) {
		if len(meta["h:"+group.Name]) != 64 {
			return false
		}
	}
	return true
}

// fieldMetadata 接收 row（当前导出）、view（字段投影）、base（可选前序账本）与 device（本机标识），返回新的字段证据，无错误。
// 首次导出时内核尚未分配整条消息时钟，接收端以消息时钟补齐。相同字段沿用原编辑时钟。
// 并行推送仅携带共同前序时钟与变动组名，不把已经移除的旧字段内容或历史凭据摘要带入新消息。
func fieldMetadata(row syncer.ChangeRecord, view fieldView, base *wbstore.SyncState, device string) map[string]string {
	out := map[string]string{"v": projectFieldVersion, "record": row.Hash, "mode": view.mode}
	valid := base != nil && !base.Deleted && validFields(base.FieldHLCs, row.EntityType, base.BaseHash, view.mode)
	if valid && base.BaseHash != row.Hash {
		out["parent"] = base.BaseHLC
	}
	for key, hash := range view.hashes {
		out["h:"+key] = hash
		if !valid {
			continue
		}
		if base.FieldHLCs["h:"+key] == hash {
			clock := base.FieldHLCs["t:"+key]
			if clock == "" {
				clock = base.BaseHLC
			}
			if clock != "" {
				out["t:"+key] = clock
			}
		} else {
			out["c:"+key] = "1"
			if base.LocalDirty {
				out["t:"+key] = syncer.EffectiveLocalHLC(base, device)
			}
		}
	}
	return out
}

// knownFields 接收已核对的 meta（字段基线）和 kind（类型），返回协议允许的键副本，无错误。
// 只复制当前类型的字段元数据，避免备份遗留的未知扩展被下一轮同步带出设备。
func knownFields(meta map[string]string, kind string) map[string]string {
	out := map[string]string{"v": projectFieldVersion, "record": meta["record"], "mode": meta["mode"]}
	if parent := meta["parent"]; parent != "" {
		out["parent"] = parent
	}
	for _, g := range changes.Groups(kind) {
		for _, prefix := range []string{"h:", "t:", "c:"} {
			k := prefix + g.Name
			if v := meta[k]; v != "" {
				out[k] = v
			}
		}
	}
	return out
}

// exportFields 接收 row（本次导出指针）、base（本机账本）和 device（本机标识），返回格式或摘要错误。
// 相同内容复用当前协议允许的键。绝不将未知元数据透传到导出，尤其不得沿用授权撤销前的摘要。
func exportFields(row *syncer.ChangeRecord, base *wbstore.SyncState, device string) error {
	if row == nil || row.Deleted || len(changes.Groups(row.EntityType)) == 0 {
		return nil
	}
	if err := checkLedgerVersion(row.EntityType, base); err != nil {
		return err
	}
	// 大多数全量导出没有变化，只需比对整条摘要和当前权限。旧基线与撤权后的导出走重新计算路径。
	if base != nil && !base.Deleted && base.BaseHash == row.Hash {
		mode := "public"
		if row.EntityType == "project" {
			var marker struct {
				Secrets bool `json:"has_secrets"`
			}
			if err := json.Unmarshal(row.Payload, &marker); err != nil {
				return err
			}
			if marker.Secrets {
				mode = "credentials"
			}
		}
		if validFields(base.FieldHLCs, row.EntityType, row.Hash, mode) {
			row.FieldHLCs = knownFields(base.FieldHLCs, row.EntityType)
			return nil
		}
	}
	view, err := splitFields(*row)
	if err != nil {
		return err
	}
	row.FieldHLCs = fieldMetadata(*row, view, base, device)
	return nil
}

// prepareFieldExport 以 ctx（导出上下文）、rows（本次记录）、device（本机标识）和 states（已核对的模块账本）批量绑定字段基线，返回读取或计算错误。
// 仅注册适配器的普通同步允许回填，独立适配器只读。一次读取账本，避免为每条任务单独查询。
// 旧记录仅在正文、基线时钟仍相同且没有本机编辑时条件回填，竞争失败可由下一轮安全重试。
func (a *ProjectsAdapter) prepareFieldExport(ctx context.Context, rows []syncer.ChangeRecord, device string, states []wbstore.SyncState) error {
	index := make(map[[2]string]*wbstore.SyncState, len(states))
	for i := range states {
		st := &states[i]
		index[[2]string{st.EntityType, st.EntityID}] = st
	}
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := &rows[i]
		if len(changes.Groups(row.EntityType)) == 0 {
			continue
		}
		base := index[[2]string{row.EntityType, row.EntityID}]
		if err := exportFields(row, base, device); err != nil {
			return err
		}
		if ctx.Value(liveProjectExport{}) == true && base != nil && !base.Deleted && !base.LocalDirty && base.BaseHash == row.Hash && base.BaseHLC != "" && !validFields(base.FieldHLCs, row.EntityType, row.Hash, row.FieldHLCs["mode"]) {
			base.FieldHLCs = row.FieldHLCs
			a.st.wb.BackfillSyncFieldHLCs(*base)
		}
	}
	return nil
}

// recoverFieldParent 接收 rec（当前同步消息指针）及 base（本机账本），返回解析或摘要错误。
// 压缩快照会丢失外层前序。仅在本机确有同源版本时恢复该时钟，防止内核把并发修改当成干净的快进或过期记录。
// 普通日志、恢复归档和无共同祖先的记录不改变，尤其不能把相隔多轮的快照推断为同次离线编辑。
func recoverFieldParent(rec *syncer.ChangeRecord, base *wbstore.SyncState) error {
	if rec.Deleted || rec.BaseHLC != "" || base == nil || base.Deleted || rec.Hash == base.BaseHash {
		return nil
	}
	parent := rec.FieldHLCs["parent"]
	if parent == "" || (parent != base.BaseHLC && parent != base.FieldHLCs["parent"]) {
		return nil
	}
	view, err := splitFields(*rec)
	if err != nil {
		return err
	}
	if !validFields(base.FieldHLCs, rec.EntityType, base.BaseHash, view.mode) {
		return nil
	}
	rec.BaseHLC = incomingFields(*rec, view)["parent"]
	return nil
}

// incomingFields 接收 rec（已规范化远端记录）和 view（当前字段组），返回重新计算的字段基线，无错误。
// 按当前可见正文重新计算每个摘要，历史端没有字段证据时从本次消息开始建立基线。
// 未经验证的变更标记和未来时钟不能参与并发裁决。
func incomingFields(rec syncer.ChangeRecord, view fieldView) map[string]string {
	fields := fieldMetadata(rec, view, nil, "")
	valid := matchesFields(rec, view)
	// 压缩后的同步快照可能没有外层前序时钟。只接受绑定当前正文、早于本次变更且与外层不矛盾的前序。
	if parent := rec.FieldHLCs["parent"]; valid && parent != "" && (rec.BaseHLC == "" || parent == rec.BaseHLC) {
		if _, ok := syncer.ParseHLC(parent); ok && syncer.CompareHLC(parent, rec.HLC) < 0 {
			fields["parent"] = parent
		}
	}
	for key := range view.hashes {
		clock := rec.HLC
		if valid {
			if candidate := rec.FieldHLCs["t:"+key]; candidate != "" {
				if _, ok := syncer.ParseHLC(candidate); ok && syncer.CompareHLC(candidate, rec.HLC) <= 0 {
					clock = candidate
				}
			}
			if fields["parent"] != "" && rec.FieldHLCs["c:"+key] == "1" {
				fields["c:"+key] = "1"
			}
		}
		if clock != "" {
			fields["t:"+key] = clock
		}
	}
	return fields
}

// 冲突摘要只展示业务字段名称，禁止暴露命令、凭据及对比值。
var fieldTitles = map[string]string{
	"weight":       "里程碑权重",
	"iteration_id": "所属迭代", "period": "迭代周期", "ending": "结束与结转决定",
	"plan_span": "计划起止日期", "issue": "议题来源", "issue_labels": "议题标签", "development": "研发关联", "dependencies": "前置任务", "dependency_overrides": "越过记录", "blocked": "阻塞", "waiting": "等待",
	"parent_task_id": "父任务", "source_todo": "原个人待办", "timing": "排程时长和最早开始", "estimate": "估算点数", "acceptance": "验收结果", "checklist": "检查项",
	"background": "背景", "proposal": "方案或资料", "criteria": "验收条件", "conclusion": "验收结论", "task_links": "关联任务",
	"membership": "所属项目组", "name": "名称", "title": "标题", "description": "说明", "tags": "标签", "links": "链接", "note": "关联笔记", "pinned": "置顶", "ai_policy": "项目 AI 使用限制", "knowledge": "引用资料与交接模板", "archived": "归档", "stage": "项目阶段", "columns": "看板列",
	"repository": "仓库关联", "scripts": "脚本", "delivery": "构建与部署配置", "task_type": "任务类型", "priority": "优先级", "milestone": "所属里程碑",
	"schedule": "截止与提醒", "workflow": "状态、结束原因和位置", "position": "位置", "done": "完成状态",
}

// fieldMerge 接收 local、remote（已过滤的两份正文）、base（账本）、opts（编辑设备）、label（本地标题）、patch（旧端文本范围）与 res（内核选择）。
// 返回合并后的载荷或空值及错误。只在两端有证据指向共同祖先时拆分字段，否则保留内核的完整冲突副本。
func fieldMerge(local, remote syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts, label string, patch legacyPatch, res *syncer.ApplyResult) (json.RawMessage, error) {
	// 接收第一次远端版本也需要保存字段基线，否则下一次本机离线编辑没有可比较的共同祖先。
	right, err := splitFields(remote)
	if err != nil {
		return nil, err
	}
	res.NewFieldHLCs = incomingFields(remote, right)
	// 旧端补丁需要本机正文作为合并底稿。账本仍存在而正文已经缺失时，禁止用不完整的补丁重建实体。
	// 本机删除胜出的回执仍由内核继续回推，避免阻塞已经登记的本地墓碑。
	if patch != nil && local.Hash == "" && res.Applied {
		return nil, errors.New("本机缺少旧版补丁对应的原始记录，请核对删除状态后重试")
	}
	if local.Hash == "" || local.Hash == remote.Hash {
		return nil, nil
	}
	// 即使内核根据最新时钟直接选中远端，也必须先检查旧客户端是否有权替换当前字段。
	if patch != nil {
		return patch.mergeLegacy(local, remote, right, base, opts, label, res)
	}
	if base == nil || base.BaseHash == "" || base.BaseHLC == "" {
		// 旧库初次相遇或恢复后丢失共同基线，内核可能直接选中远端。两份正文都交给冲突中心保留。
		if res.Conflict == nil {
			res.Conflict = syncer.NewConflictRecord(syncer.ConflictBuildParams{Module: SyncModProjects, EntityType: local.EntityType, EntityID: local.EntityID,
				Kind: "edit_conflict", Winner: "remote", Label: label, LocalPayload: local.Payload, RemotePayload: remote.Payload,
				LocalHLC: syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), RemoteHLC: remote.HLC, RemoteDeviceName: remote.DeviceName})
			res.Conflict.Summary = "「" + label + "」缺少共同同步基线，已保留双方内容，请核对后选择。"
		}
		return nil, nil
	}
	if base.Deleted || res.Conflict == nil {
		return nil, nil
	}
	left, err := splitFields(local)
	if err != nil {
		return nil, err
	}
	if left.mode != right.mode || left.fixed != right.fixed || !validFields(base.FieldHLCs, local.EntityType, base.BaseHash, left.mode) {
		return nil, nil
	}
	// 未推送编辑直接与共同基线比较。两端均已独立推送时，只有同一前序时钟且本机没有第三次编辑才合并。
	parent := remote.BaseHLC
	sameParent := parent == base.BaseHLC
	siblings := local.Hash == base.BaseHash && parent != "" && base.FieldHLCs["parent"] == parent && res.NewFieldHLCs["parent"] == parent
	if !sameParent && !siblings {
		return nil, nil
	}
	var conflicts []string
	var disputed []changes.Group
	merged := maps.Clone(left.values)
	if local.EntityType == "task" {
		if err := mergeTaskRelations(local.Payload, remote.Payload, merged); err != nil {
			return nil, err
		}
	}
	localClock := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
	for _, group := range changes.Groups(local.EntityType) {
		key := group.Name
		// 资料关联与交接模板具有独立版本，项目写入前统一合并两端，禁止作为互斥正文交给用户二选一。
		if local.EntityType == "project" && key == "knowledge" {
			continue
		}
		if local.EntityType == "task" && (key == "issue" || key == "development" || key == "dependencies" || key == "dependency_overrides") {
			continue
		}
		// 每条关联有独立版本。先合并再生成两侧正文候选，用户选择任一正文都不会撤销另一端的关联。
		if local.EntityType == "requirement" && key == "task_links" {
			var a, b requirement.Links
			if json.Unmarshal(left.values[key], &a) != nil || json.Unmarshal(right.values[key], &b) != nil {
				return nil, errors.New("需求关联无法合并")
			}
			data, err := json.Marshal(a.Merge(b))
			if err != nil {
				return nil, err
			}
			merged[key] = data
			continue
		}
		// 按稳定子项合并。竞争项待选择时，两个候选都先吸收无争议的新增、勾选及移除。
		if local.EntityType == "task" && key == "checklist" {
			a, b, conflict, err := mergeChecks(left.values[key], right.values[key])
			if err != nil {
				return nil, err
			}
			if len(a) == 0 {
				delete(merged, key)
				continue
			}
			merged[key] = a
			if conflict {
				left.values[key], right.values[key] = a, b
				conflicts = append(conflicts, fieldTitles[key])
				disputed = append(disputed, group)
				// 两端在用户核对前也要选择相同的临时版本，避免传输顺序导致反复回推。
				if string(b) > string(a) {
					merged[key] = b
				}
			}
			continue
		}
		l, r := left.hashes[key], right.hashes[key]
		localChanged, remoteChanged := l != base.FieldHLCs["h:"+key], r != base.FieldHLCs["h:"+key]
		clock := localClock
		if !sameParent {
			localChanged = base.FieldHLCs["c:"+key] == "1"
			remoteChanged = res.NewFieldHLCs["c:"+key] == "1"
			if t := base.FieldHLCs["t:"+key]; t != "" {
				clock = t
			}
		}
		winner, conflict, valid := (changes.Difference{Local: l, Remote: r, LocalChanged: localChanged, RemoteChanged: remoteChanged, Clock: syncer.CompareHLC(clock, res.NewFieldHLCs["t:"+key])}).Choose()
		if !valid {
			return nil, nil
		}
		// 两端同时改动外发策略时优先禁用。仍保留两份选择供人工核对，时钟较新不能自动放宽范围。
		if key == "ai_policy" && local.EntityType == "project" {
			if right.values[key] == nil {
				continue
			}
			if conflict {
				winner = string(right.values[key]) == `"disabled"`
			}
		}
		if conflict {
			conflicts = append(conflicts, fieldTitles[key])
			disputed = append(disputed, group)
		}
		if winner {
			copyGroup(merged, right.values, group)
		}
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	if len(conflicts) == 0 {
		res.Conflict = nil
	} else {
		// 冲突中心按整份正文恢复。两份候选都必须先包含所有无争议的修改，只在实际竞争的字段上不同。
		localChoice, remoteChoice := maps.Clone(merged), maps.Clone(merged)
		for _, group := range disputed {
			copyGroup(localChoice, left.values, group)
			copyGroup(remoteChoice, right.values, group)
		}
		lraw, err := json.Marshal(localChoice)
		if err != nil {
			return nil, err
		}
		rraw, err := json.Marshal(remoteChoice)
		if err != nil {
			return nil, err
		}
		res.Conflict = syncer.NewConflictRecord(syncer.ConflictBuildParams{Module: SyncModProjects, EntityType: local.EntityType, EntityID: local.EntityID,
			Kind: "field_conflict", Winner: "merged", Label: label, LocalPayload: lraw, RemotePayload: rraw,
			LocalHLC: localClock, RemoteHLC: remote.HLC, RemoteDeviceName: remote.DeviceName})
		res.Conflict.Summary += "。需核对" + strings.Join(conflicts, "、")
	}
	return raw, nil
}

// copyGroup 接收 dst、src（目标、来源字段映射）和 group（业务字段组），原地替换该组，无返回值或错误。
// 缺失的可选字段代表用户主动清除。仅复制存在的值会让旧提醒或原里程碑在合并后重新出现。
func copyGroup(dst, src map[string]json.RawMessage, group changes.Group) {
	for _, name := range group.Fields {
		delete(dst, name)
		if v, ok := src[name]; ok {
			dst[name] = v
		}
	}
}

// mergeChecks 接收 a、b（两端原始检查清单），返回合并后的两侧候选、是否需人工确认及格式错误。
// 历史空字段和空集合等价，导出时统一省略。只操作本次比较的副本，不改写传入的同步正文。
func mergeChecks(a, b json.RawMessage) (json.RawMessage, json.RawMessage, bool, error) {
	var local, remote board.Checklist
	if len(a) > 0 && json.Unmarshal(a, &local) != nil || len(b) > 0 && json.Unmarshal(b, &remote) != nil {
		return nil, nil, false, errors.New("无法解析任务检查清单")
	}
	left, right, conflict := local.Merge(remote)
	if len(left) == 0 {
		return nil, nil, false, nil
	}
	l, err := json.Marshal(left)
	if err != nil {
		return nil, nil, false, err
	}
	if !conflict {
		return l, l, false, nil
	}
	r, err := json.Marshal(right)
	return l, r, true, err
}

// mergeTaskRelations 接收 left、right（已校验的两侧任务正文）和 merged（候选字段表），只更新关系及历史，返回解析或历史冲突错误。
// 合并后两侧争议候选都使用同一份子项，避免用户选择标题时顺带抹掉其他设备添加的依赖或人工说明。
func mergeTaskRelations(left, right json.RawMessage, merged map[string]json.RawMessage) error {
	var a, b board.Work
	if err := json.Unmarshal(left, &a); err != nil {
		return err
	}
	if err := json.Unmarshal(right, &b); err != nil {
		return err
	}
	history, err := a.History.Merge(b.History)
	if err != nil {
		return err
	}
	// 只合并用户已确认的共同版本。平台页面和方向由下次在线核对决定，合并不触发外部操作。
	if link := a.Issue.Merge(b.Issue); link != nil {
		merged["issue"], err = json.Marshal(link)
		if err != nil {
			return err
		}
	}
	if numbers := a.PreviousNumbers.Merge(b.PreviousNumbers); len(numbers) > 0 {
		merged["previous_numbers"], err = json.Marshal(numbers)
		if err != nil {
			return err
		}
	}
	if log := a.Deliveries.Merge(b.Deliveries); len(log) > 0 {
		merged["deliveries"], err = json.Marshal(log)
		if err != nil {
			return err
		}
	}
	if refs := a.Development.Merge(b.Development); len(refs) > 0 {
		merged["development"], err = json.Marshal(refs)
		if err != nil {
			return err
		}
	}
	edges := a.Requires.Merge(b.Requires)
	if len(edges) > 0 {
		merged["dependencies"], err = json.Marshal(edges)
		if err != nil {
			return err
		}
	}
	if len(history) > 0 {
		merged["dependency_overrides"], err = json.Marshal(history)
	}
	return err
}
