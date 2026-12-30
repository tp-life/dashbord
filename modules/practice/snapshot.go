// 学习快照在同一个 SQLite 事务内读取或切换。请求级归档只携带已授权的记录，避免并发备份改变同步范围。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// readPreferences 将便携设置读入 dst（*PracticeSettings），返回存在标记和查询、解密或解码错误。
// 首次编辑前沿用内核旧键。事务中只访问模块表，避免在单连接宿主中嵌套读取。
func (s *Store) readPreferences(dst *PracticeSettings) (bool, error) {
	var value string
	err := s.db().QueryRow("SELECT body FROM practice_preferences WHERE id=1").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		if s.tx != nil {
			if s.legacyPreferences != nil {
				*dst = *s.legacyPreferences
				return true, nil
			}
			return false, nil
		}
		return s.getSettingJSON(practiceSettingsKey, dst)
	}
	if err != nil {
		return false, err
	}
	if cipher := s.wb.Cipher(); cipher != nil {
		value, err = cipher.Decrypt(value)
		if err != nil {
			return false, err
		}
	}
	return true, json.Unmarshal([]byte(value), dst)
}

// storePreferences 接收 cfg（规范化学习偏好），写入模块独占的单行设置，返回序列化、加密或数据库错误。
// 旧键保留供迁移前读取，后续以模块行为准，使恢复偏好与其他记录可以共同回滚。
func (s *Store) storePreferences(cfg PracticeSettings) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	body := string(raw)
	if cipher := s.wb.Cipher(); cipher != nil {
		body, err = cipher.Encrypt(body)
		if err != nil {
			return err
		}
	}
	_, err = s.db().Exec("INSERT INTO practice_preferences(id,body) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", body)
	return err
}

// archiveKey 限定设备归档的持有者，防止同一请求的不同库相互复用数据。
type archiveKey struct{ adapter *PracticeAdapter }

// PrepareDeviceArchive 接收请求 ctx、内核选项 opts 和用途 purpose（string），返回固定记录的子上下文。
// 保护副本只进入宿主本机加密通道。整机备份必须另行授权，未知用途或查询失败均中止。
func (a *PracticeAdapter) PrepareDeviceArchive(ctx context.Context, opts syncer.ExportOpts, purpose string) (context.Context, error) {
	var sensitive bool
	switch purpose {
	case "pre_restore_guard":
		sensitive = true
	case "full_backup", "module_snapshot":
		cfg, err := a.st.GetPracticeLocalSettings()
		if err != nil {
			return nil, err
		}
		// 模块恢复时间点是可独立还原的远端归档，仍需本机备份许可，不能借实时同步权限上传。
		sensitive = cfg.InterviewBackup
	default:
		return nil, errors.New("未知学习归档用途")
	}
	records, err := a.snapshot(ctx, sensitive, purpose)
	if err != nil {
		return nil, err
	}
	if _, err = validateSnapshot(records); err != nil {
		return nil, fmt.Errorf("学习归档无法完整恢复：%w", err)
	}
	// 清单仅进入独立恢复副本。实时同步没有这个实体，不能把备份授权带到另一台设备的设置里。
	manifest, err := describeArchive(records, sensitive)
	if err != nil {
		return nil, err
	}
	records = append(records, makeRec("archive", "practice-v2", manifest))
	return context.WithValue(ctx, archiveKey{a}, records), nil
}

// ConfirmLocalDelete 接收同步上下文、类型及标识（string），返回是否允许推断删除，无异常。
// 所有本地删除均显式登记。导出缺项可能来自授权缩小，不能据此清空其他设备的历史。
func (a *PracticeAdapter) ConfirmLocalDelete(context.Context, string, string) bool { return false }

// legacySyncEntity 接收实体类型 kind（string），返回 v1 是否支持该类型，无外部读取或错误。
// 同步单项和全量使用相同的开放范围，未知类型默认留在本机。评分更正与敏感内容还要分别经过版本和权限检查。
// 独立归档由新客户端验证和还原，不按在线旧设备裁剪，否则备份会漏掉目标、学习停点和已授权的记忆。
func legacySyncEntity(kind string) bool {
	switch kind {
	case "attempt", "draft", "answer", "flag", "list", "interview", "interview_msg", "deck", "card", "card_review", "settings":
		return true
	}
	return false
}

// copyArchiveRecord 接收一条冻结记录 r，返回与归档互不共享可变字段的副本，无错误。
// 宿主可能填充时钟、加密或重用载荷缓冲区，不能让后续单项读取因这些操作偏离已验证的清单。
func copyArchiveRecord(r syncer.ChangeRecord) syncer.ChangeRecord {
	r.Payload = slices.Clone(r.Payload)
	r.FieldHLCs = maps.Clone(r.FieldHLCs)
	return r
}

// ExportAll 接收请求上下文和内核选项，返回本次用途的规范化记录或读取错误。学习数据不含可携带凭据。
func (a *PracticeAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if frozen, ok := ctx.Value(archiveKey{a}).([]syncer.ChangeRecord); ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		records := make([]syncer.ChangeRecord, len(frozen))
		for i, r := range frozen {
			records[i] = copyArchiveRecord(r)
		}
		return records, nil
	}
	if err := a.st.flushPending(); err != nil {
		return nil, err
	}
	cfg, err := a.st.GetPracticeLocalSettings()
	if err != nil {
		return nil, err
	}
	return a.snapshot(ctx, cfg.InterviewSync, "sync")
}

// snapshot 接收 ctx、是否包含面试（bool）和导出用途，返回同一读取版本的所有实体，错误时不返回半份快照。
// 先在事务外读取旧版偏好，再优先采用事务内新值。升级后不再写旧键，避免并发修改被旧值覆盖。
func (a *PracticeAdapter) snapshot(ctx context.Context, sensitive bool, purpose string) ([]syncer.ChangeRecord, error) {
	cfg, err := a.st.GetPracticeSettings()
	if err != nil {
		return nil, err
	}
	tx, err := a.st.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	reader := NewPracticeAdapter(&Store{wb: a.st.wb, tx: tx})
	if _, err = reader.st.readPreferences(&cfg); err != nil {
		return nil, err
	}
	out, err := reader.collect(cfg, sensitive)
	if err != nil {
		return nil, err
	}
	memories, err := reader.st.memoryRecords(purpose, "")
	if err != nil {
		return nil, err
	}
	out = append(out, memories...)
	if purpose == "sync" {
		// 按同一读事务的设备版本筛选，避免先导出旧数据再套用新到达的权限声明。
		// 独立备份不受旧端限制。隐藏记录不代表删除，升级后可再次通过全量比较补传。
		blocked, err := reader.st.incompatibleReviewPeer()
		if err != nil {
			return nil, err
		}
		legacy, err := reader.st.legacyRatings()
		if err != nil {
			return nil, err
		}
		oldDoubts, err := reader.st.legacyDoubts()
		if err != nil {
			return nil, err
		}
		if blocked || legacy || oldDoubts {
			out = slices.DeleteFunc(out, func(r syncer.ChangeRecord) bool {
				return (oldDoubts && r.EntityType == doubtKind) || (blocked && !legacySyncEntity(r.EntityType)) || (legacy && correctedRating(r))
			})
		}
	}
	// 取消请求或事务结束失败时不能交付一份看似完整的归档，避免上层误用已失效的快照。
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// restricted 判断 kind（实体类型）、id（稳定键）、payload（原始消息）及删除标记 deleted是否涉及面试原文或衍生卡片。
// 返回敏感标记及解码、查询错误。评分随卡片一起隔离，防止仅凭评分重建私人面试活动。
func (s *Store) restricted(kind, id string, payload json.RawMessage, deleted bool) (bool, error) {
	switch kind {
	case libraryEntity:
		// 每次复述显式固定来源分类，父版本未到达也能判断授权。缺少类别时保守拒绝。
		var e domain.LibraryEvent
		if deleted || json.Unmarshal(payload, &e) != nil || e.Kind == "" {
			return true, errors.New("无法确认内容库记录的授权范围")
		}
		return e.Private(), nil
	case "interview", "interview_msg":
		return true, nil
	case "card", "card_review", "review_void", "relearn":
		var ref struct {
			Source string `json:"source_kind"`
			Card   string `json:"card_id"`
		}
		if !deleted && len(payload) > 0 {
			if err := json.Unmarshal(payload, &ref); err != nil {
				return true, err
			}
			if ref.Source == "interview" {
				return true, nil
			}
		}
		if kind == "relearn" {
			steps, err := s.relearnRows(id, "", "")
			if err != nil {
				return true, err
			}
			if deleted {
				if len(steps) == 0 {
					return true, nil
				}
				ref.Card = steps[0].Card
			} else if len(steps) > 0 && steps[0].Card != ref.Card {
				return true, errReuse
			}
			id = ref.Card
		} else if kind == "review_void" && deleted {
			card, err := s.voidOwner(id)
			if err != nil || card == "" {
				return true, err
			}
			id = card
		} else if kind == "card_review" || kind == "review_void" {
			// 删除消息没有可信父项。即使远端提供另一个普通卡片编号，也必须按本机关系核对评分归属。
			review, err := s.GetPracticeCardReview(id)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return true, err
			}
			if deleted {
				if review == nil {
					return true, nil
				}
				ref.Card = review.CardID
			} else if review != nil && review.CardID != ref.Card {
				return true, errors.New("复习记录不能更换所属卡片")
			}
			if ref.Card == "" {
				return true, nil
			}
			id = ref.Card
		}
		card, err := s.GetPracticeCard(id)
		if errors.Is(err, ErrNotFound) {
			return kind != "card", nil
		}
		if err != nil {
			return true, err
		}
		return card.SourceKind == "interview", nil
	}
	return false, nil
}

// ExportEntity 接收上下文、类型与稳定键（string）及内核选项，返回获准导出的单条记录。
// 未找到返回空，未授权与查询失败均显式报错，避免调用方把授权变化识别为删除。
func (a *PracticeAdapter) ExportEntity(ctx context.Context, kind, id string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if frozen, ok := ctx.Value(archiveKey{a}).([]syncer.ChangeRecord); ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for i := range frozen {
			if frozen[i].EntityType == kind && frozen[i].EntityID == id {
				record := copyArchiveRecord(frozen[i])
				return &record, nil
			}
		}
		return nil, nil
	}
	// 旧键和本机配置由内核提供，必须在事务外读取，以兼容只有一条连接的宿主。
	local, err := a.st.GetPracticeLocalSettings()
	if err != nil {
		return nil, err
	}
	var fallback *PracticeSettings
	if kind == "settings" {
		cfg, err := a.st.GetPracticeSettings()
		if err != nil {
			return nil, err
		}
		fallback = &cfg
	}
	tx, err := a.st.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	reader := NewPracticeAdapter(&Store{wb: a.st.wb, tx: tx, legacyPreferences: fallback})
	rec, err := reader.syncRecord(ctx, kind, id, opts, local)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return rec, nil
}

// syncRecord 接收上下文、类型和标识（string）、导出选项和本机设置，返回获准的记录或权限、存储错误。
// 在调用方的只读事务内一起核对协议、记忆授权和卡片归属，防止并发修改使正文与授权来自不同版本。
func (a *PracticeAdapter) syncRecord(ctx context.Context, kind, id string, opts syncer.ExportOpts, local PracticeLocalSettings) (*syncer.ChangeRecord, error) {
	if !legacySyncEntity(kind) {
		blocked, err := a.st.incompatibleReviewPeer()
		if err != nil {
			return nil, err
		}
		if blocked {
			return nil, errors.New("其他设备仍使用旧版学习协议。请升级旧设备并在该设备保存学习设置、完成同步")
		}
	}
	if kind == "tutor_memory" {
		records, err := a.st.memoryRecords("sync", id)
		if err != nil || len(records) == 0 {
			return nil, err
		}
		return &records[0], nil
	}
	rec, err := a.exportOne(ctx, kind, id, opts)
	if err != nil || rec == nil {
		return rec, err
	}
	if kind == doubtKind {
		if blocked, err := a.st.legacyDoubts(); err != nil {
			return nil, err
		} else if blocked {
			return nil, errors.New("其他设备尚未支持复习标疑，请升级后重新同步学习设置")
		}
	}
	if correctedRating(*rec) {
		if legacy, e := a.st.legacyRatings(); e != nil {
			return nil, e
		} else if legacy {
			return nil, errors.New("其他设备尚未支持评分更正，请升级后重新同步学习设置")
		}
	}
	if !local.InterviewSync {
		denied, err := a.st.restricted(kind, id, rec.Payload, false)
		if err != nil {
			return nil, err
		}
		if denied {
			return nil, errors.New("未允许同步面试内容")
		}
	}
	return rec, nil
}

// archiveManifest 描述当前归档覆盖的数据。仅统计已获准导出的类型，避免泄露未授权记录的存在、数量或标题。
type archiveManifest struct {
	Version    int            `json:"version"`
	Interviews bool           `json:"interviews"`
	Counts     map[string]int `json:"counts"`
	Digest     string         `json:"digest"`
}

// describeArchive 接收记录与面试覆盖范围，返回逐类计数、内容摘要或编码错误。按键计算，传输顺序不会改变摘要。
func describeArchive(records []syncer.ChangeRecord, private bool) (archiveManifest, error) {
	manifest := archiveManifest{Version: 2, Interviews: private, Counts: map[string]int{}}
	hashes := map[string]map[string]string{}
	for _, r := range records {
		if r.EntityType == "archive" {
			continue
		}
		if r.Deleted {
			return manifest, errors.New("独立学习归档不应携带增量删除标记")
		}
		if hashes[r.EntityType] == nil {
			hashes[r.EntityType] = map[string]string{}
		}
		hashes[r.EntityType][r.EntityID] = r.Hash
		manifest.Counts[r.EntityType]++
	}
	digest, err := syncer.CanonicalHash(hashes)
	manifest.Digest = digest
	return manifest, err
}

// validateSnapshot 检查 records（快照记录）的键、摘要及必要父项，返回是否覆盖面试和预检错误。
// 空集合不代表用户要求清库。旧快照没有单独的范围声明，缺少面试记录时保留本机面试。
func validateSnapshot(records []syncer.ChangeRecord) (bool, error) {
	seen := map[[2]string]bool{}
	parents := map[[2]string]bool{}
	// 完整快照可以在替换本地数据前核实裁决来源。仅索引元数据，避免复制大段路线内容。
	type branch struct {
		Goal     string `json:"goal_id"`
		Sequence int64  `json:"sequence"`
		Resolves string `json:"resolves"`
	}
	branches := map[string]branch{}
	routeImports := map[string]domain.Revision{}
	var routeUndos []domain.Revision
	private := false
	doubtCards := map[string]bool{}
	interviewCards := map[string]bool{}
	reportFields := map[[2]string][]domain.ReportEdit{}
	var budgets []domain.BudgetRule
	var advice []domain.AdviceRule
	var breaks []domain.BreakRevision
	var shares []domain.ShareReceipt
	var research []domain.ResearchEvent
	library := map[string]domain.LibraryEvent{}
	editions := map[string]domain.SubjectEdition{}
	words := map[string]domain.LanguageEntry{}
	var exercises []domain.LanguageEntry
	var labs []domain.LabRevision
	var drills []domain.DrillEvent
	groups := map[string][]domain.RelearnEvent{}
	ratings := map[string]practiceCardReviewPayload{}
	evidence := map[string]domain.Evidence{}
	var manifest *archiveManifest
	var batches []domain.MaterialBatch
	var materials []domain.MaterialRevision
	var relations []domain.RelationRevision
	var manifestHash string
	for _, r := range records {
		if r.EntityType == "evidence" && r.Deleted {
			return false, errors.New("证据撤回必须保存原始记录")
		}
		k := [2]string{r.EntityType, r.EntityID}
		if _, ok := seen[k]; ok || strings.TrimSpace(r.EntityID) == "" {
			return false, errors.New("学习快照包含空标识或重复记录")
		}
		seen[k] = !r.Deleted
		switch r.EntityType {
		case "archive":
			if r.Deleted || r.EntityID != "practice-v2" || json.Unmarshal(r.Payload, &manifest) != nil || manifest == nil || manifest.Version != 2 {
				return false, errors.New("学习归档清单版本不支持或已损坏")
			}
			manifestHash = r.Hash
		case "settings":
			if r.EntityID != "practice" || r.Deleted {
				return false, errors.New("学习偏好标识不正确")
			}
		case "interview", "interview_msg":
			private = private || !r.Deleted
		case "report", "report_edit":
			_, edit, err := decodeReport(r)
			if err != nil {
				return false, err
			}
			if r.EntityType == "report_edit" {
				if edit.Report != "" {
					parents[[2]string{"report", edit.Report}] = true
				}
				k := [2]string{edit.Report, edit.Field}
				reportFields[k] = append(reportFields[k], edit)
			}
		case "tutor_budget":
			rule, err := decodeBudget(r)
			if err != nil {
				return false, err
			}
			budgets = append(budgets, rule)
		case "tutor_reminder":
			rule, err := decodeAdvice(r)
			if err != nil {
				return false, err
			}
			advice = append(advice, rule)
		case "tutor_memory":
			if _, err := decodeMemory(r); err != nil {
				return false, err
			}
		case "exercise", "drill", "submission", "drill_cause":
			var e domain.DrillEvent
			if r.Deleted || json.Unmarshal(r.Payload, &e) != nil || e.ID != r.EntityID || e.Entity() != r.EntityType {
				return false, errors.New("训练快照缺少原始操作或实体类型错误")
			}
			drills = append(drills, e)
		case researchEntity:
			e, err := decodeResearch(r)
			if err != nil {
				return false, err
			}
			research = append(research, e)
		case shareEntity:
			v, err := decodeShare(r)
			if err != nil {
				return false, err
			}
			shares = append(shares, v)
		case growthEntity:
			if err := checkGrowthMarker(r); err != nil {
				return false, err
			}
		case libraryEntity:
			e, err := decodeLibrary(r)
			if err != nil {
				return false, err
			}
			library[e.ID] = e
			private = private || e.Private()
		case subjectEntity:
			e, err := decodeSubject(r)
			if err != nil {
				return false, err
			}
			editions[e.ID] = e
		case languageEntity:
			e, err := decodeLanguage(r)
			if err != nil {
				return false, err
			}
			if e.Kind == "word" {
				words[e.ID] = e
			} else {
				exercises = append(exercises, e)
			}
		case "lab_revision":
			v, err := decodeLab(r)
			if err != nil {
				return false, err
			}
			labs = append(labs, v)
		case "card_receipt":
			b, err := decodeCardReceipt(r)
			if err != nil {
				return false, err
			}
			// 被删除的普通卡可缺席，撤销回执的原始保护点却必须完整，否则恢复后无法防重。
			if b.Undo != "" {
				parents[[2]string{"card_receipt", b.Undo}] = true
			}
		case "material_batch":
			batch, err := decodeMaterialBatch(r)
			if err != nil {
				return false, err
			}
			batches = append(batches, batch)
		case "material":
			row, err := decodeMaterial(r)
			if err != nil {
				return false, err
			}
			materials = append(materials, row)
		case "relation":
			row, err := decodeRelation(r)
			if err != nil {
				return false, err
			}
			relations = append(relations, row)
		case "navigation":
			if _, err := decodeNavigation(r); err != nil {
				return false, err
			}
		case "review_break":
			if r.Deleted {
				return false, errors.New("休假安排不允许物理删除")
			}
		case doubtKind:
			if !r.Deleted {
				d, err := decodeDoubt(r)
				if err != nil {
					return false, err
				}
				doubtCards[d.Card] = true
				parents[[2]string{"card", d.Card}] = true
			}
		case "relearn":
			if !r.Deleted {
				e, err := decodeRelearn(r)
				if err != nil {
					return false, err
				}
				groups[e.Review] = append(groups[e.Review], e)
			}
		case "review_void", "attempt", "flag", "draft", "answer", "deck", "card", "card_review", "list", "goal", "revision", "review_policy", "evidence", "study_day", "plan_revision", "session", "resume":
		default:
			return false, fmt.Errorf("不支持的学习实体 %q，请升级后重试", r.EntityType)
		}
		if r.Deleted {
			continue
		}
		h, err := syncer.CanonicalHash(r.Payload)
		if err != nil || r.Hash == "" || h != r.Hash || !strings.HasPrefix(strings.TrimSpace(string(r.Payload)), "{") {
			return false, fmt.Errorf("学习快照 %s 摘要或内容不正确", r.EntityType)
		}
		var ref struct {
			Goal      string `json:"goal_id"`
			Card      string `json:"card_id"`
			Interview string `json:"interview_id"`
			Deck      string `json:"deck_id"`
			Source    string `json:"source_kind"`
		}
		if err = json.Unmarshal(r.Payload, &ref); err != nil {
			return false, err
		}
		switch r.EntityType {
		case "review_break":
			var b domain.BreakRevision
			if json.Unmarshal(r.Payload, &b) != nil || b.ID != r.EntityID || b.Validate() != nil {
				return false, errors.New("休假修订格式或标识错误")
			}
			breaks = append(breaks, b)
		case "evidence":
			// 整机恢复必须包含原始提交和每一份父修订，来源评分则允许撤销。分支指向其他提交时拒绝整份恢复。
			var e domain.Evidence
			if json.Unmarshal(r.Payload, &e) != nil || e.ID != r.EntityID || e.Validate() != nil {
				return false, errors.New("掌握度记录格式或操作标识不正确")
			}
			evidence[e.ID] = e
			parents[[2]string{"evidence", e.Root}] = true
			for _, id := range e.Parents {
				parents[[2]string{"evidence", id}] = true
			}
		case "review_policy":
			// 修订可以乱序同步，完整归档却必须能追溯至初始版本，防止还原时无声丢失切换历史。
			var revision reviewRevision
			if err = json.Unmarshal(r.Payload, &revision); err != nil {
				return false, err
			}
			if err = revision.validate(); err != nil {
				return false, err
			}
			if revision.ID != r.EntityID {
				return false, errors.New("复习策略快照标识不一致")
			}
			if revision.Parent != "" {
				parents[[2]string{"review_policy", revision.Parent}] = true
			}
		case "plan_revision", "session", "resume":
			var event domain.StudyEvent
			if err = json.Unmarshal(r.Payload, &event); err != nil {
				return false, err
			}
			parents[[2]string{"study_day", event.Day.ID()}] = true
			if event.Point != nil {
				parents[[2]string{"session", event.Point.Session}] = true
			}
		case "goal", "revision":
			// 恢复必须拥有完整保护点，不能依赖未来可能到达的同步消息补齐撤销依据。
			var rev domain.Revision
			if json.Unmarshal(r.Payload, &rev) != nil || rev.ValidateRouteReceipt() != nil {
				return false, errors.New("路线包保护点格式不正确")
			}
			if rev.RouteImport != nil {
				routeImports[rev.ID] = rev
			}
			if rev.RouteUndo != "" {
				routeUndos = append(routeUndos, rev)
			}
			if r.EntityType == "goal" {
				break
			}
			var entry branch
			if err = json.Unmarshal(r.Payload, &entry); err != nil {
				return false, err
			}
			branches[r.EntityID] = entry
			parents[[2]string{"goal", ref.Goal}] = true
		case "card_review", "review_void":
			if r.EntityType == "card_review" {
				var rating practiceCardReviewPayload
				if err = json.Unmarshal(r.Payload, &rating); err != nil {
					return false, err
				}
				// 原评分用于核对重练起点，更正仅影响排期。在清理原库之前拒绝断链或同号异文。
				if _, err = rating.Changes.Merge(nil); err != nil {
					return false, err
				}
				ratings[r.EntityID] = rating
			}
			parents[[2]string{"card", ref.Card}] = true
		case "interview_msg":
			parents[[2]string{"interview", ref.Interview}] = true
		case "card":
			if ref.Source == "interview" {
				interviewCards[r.EntityID] = true
				private = true
			}
			if ref.Deck != "" && ref.Deck != DefaultPracticeDeckID {
				parents[[2]string{"deck", ref.Deck}] = true
			}
		}
	}
	// 归档不会再收到迟到的父项。所有分支必须可重建，任何一条断链都在替换主库前终止。
	for _, e := range library {
		if e.Parent != "" {
			if err := e.CheckParent(library[e.Parent]); err != nil {
				return false, err
			}
		}
	}
	for _, e := range editions {
		if e.Parent != "" {
			if err := e.CheckParent(editions[e.Parent]); err != nil {
				return false, err
			}
		}
	}
	// 生词和作答可以乱序到达，但整份归档必须能够还原每一条作答的原句。
	for _, e := range exercises {
		if err := e.CheckOrigin(words[e.Root]); err != nil {
			return false, err
		}
	}
	// 归档没有后续消息补全缺项，必须在清空本机数据前确认每个重练都能独立还原。
	for id, events := range groups {
		state, err := domain.ReplayRelearn(events)
		rating := ratings[id]
		if err != nil || state.Incomplete || rating.Grade != "again" || rating.CardID != state.Root.Card || rating.Cloze != state.Root.Cloze {
			return false, errors.New("学习快照的重练步骤或关联评分不完整")
		}
	}
	for _, undo := range routeUndos {
		if !routeImports[undo.RouteUndo].MatchesRouteUndo(undo) {
			return false, errors.New("路线撤销缺少相符的导入保护点")
		}
	}
	for _, r := range branches {
		if r.Resolves == "" {
			continue
		}
		original, ok := branches[r.Resolves]
		if !ok || original.Goal != r.Goal || original.Sequence >= r.Sequence {
			return false, errors.New("目标冲突裁决缺少同一目标的早期分支")
		}
	}
	if !seen[[2]string{"settings", "practice"}] || !seen[[2]string{"deck", DefaultPracticeDeckID}] {
		return false, errors.New("学习快照缺少偏好或默认牌组，已停止恢复")
	}
	for k, live := range seen {
		if live && k[0] == "review_void" && seen[[2]string{"card_review", k[1]}] {
			return false, errors.New("快照包含已经撤销的评分")
		}
	}
	if err := checkShareRefs(shares, seen); err != nil {
		return false, err
	}
	// 先收齐所有父项再核对，归档记录顺序不应影响授权结果。
	for id := range doubtCards {
		if interviewCards[id] {
			return false, errCardPrivacy
		}
	}
	for k := range parents {
		if !seen[k] {
			return false, fmt.Errorf("学习快照缺少关联的 %s", k[0])
		}
	}
	// 已删除或尚未同步的概念允许暂时悬空，但关系本身必须保留完整的修订链，不能用缺项归档覆盖本机历史。
	shelf, materialErr := domain.MaterialHistory(materials)
	if materialErr != nil {
		return false, materialErr
	}
	for _, item := range shelf {
		if item.Status == "incomplete" {
			return false, errors.New("资料快照缺少同一资料的父版本")
		}
	}
	// 允许同步过程暂时只有半个批次，正式恢复必须双向核对清单与每个保护点的原始修订。
	if _, missing := domain.MaterialMatchHistory(shelf); missing {
		return false, errors.New("资料核对记录或配对修订缺失")
	}
	if _, missing := domain.MaterialProtections(batches, shelf); missing {
		return false, errors.New("资料导入保护点或关联修订缺失")
	}
	states, relationErr := domain.RelationHistory(relations)
	if relationErr != nil {
		return false, relationErr
	}
	for _, state := range states {
		if state.Status == "incomplete" {
			return false, errors.New("知识关系快照缺少同一关系的父版本")
		}
	}
	// 报告可以从已移除的学习来源独立恢复，但批注和回收分支必须具有同字段的完整父链。
	for _, edits := range reportFields {
		if p, e := domain.ReplayReportField(edits); e != nil || p.Incomplete {
			return false, errors.New("报告操作缺少同一字段的上级版本")
		}
	}
	// 完整恢复不能丢掉暂时被其他分支覆盖的暂停版本。仅检查图的完整性，不依赖恢复设备的当前日期。
	if p, e := domain.ReplayBudgets(budgets); e != nil || p.Incomplete {
		return false, errors.New("导师预算修订链不完整")
	}
	if p, e := domain.ReplayAdvice(advice); e != nil || p.Incomplete {
		return false, errors.New("提醒偏好的修订链不完整")
	}
	if domain.ReplayBreaks(breaks, time.Time{}, "UTC").Incomplete {
		return false, errors.New("休假安排缺少上级版本或顺序错误")
	}
	// 单条同步允许跨批次到达。整机恢复先核对作答链、题目版本与自动证据，缺一项都不能覆盖现有数据。
	// 备份必须可独立还原，不能依赖另一台设备之后再提供父项。
	if _, missing, err := domain.ReplayResearch(research); err != nil || missing {
		return false, errors.New("源码研究记录缺少原始任务或存在冲突")
	}
	if _, missing, err := domain.LabHeads(labs); err != nil || missing {
		return false, errors.New("编程实验室快照缺少上游或存在非法分支")
	}
	board, err := domain.ReplayDrills(drills)
	if err != nil || board.Incomplete {
		return false, errors.New("训练快照的题目版本或作答链不完整")
	}
	for _, r := range board.Attempts {
		if r.Concept == "" || r.Diagnostic {
			continue
		}
		e := evidence[r.ID]
		if e.Ref != r.ID || e.Kind != r.EvidenceKind() || e.Concept != r.Concept || e.Scene != r.Scene {
			return false, errors.New("训练快照缺少关联的掌握度证据")
		}
	}
	for _, e := range evidence {
		if (e.Kind == "quiz" || e.Kind == "retell") && !(domain.TrainingFacts{Drills: board.Attempts}).Available(e) {
			return false, errors.New("训练证据的原始作答不匹配")
		}
		root := evidence[e.Root]
		if root.ID != root.Root || root.Scene != e.Scene || root.Concept != e.Concept {
			return false, errors.New("复核与原始证据不匹配")
		}
		seq := 0
		for _, p := range e.Parents {
			parent := evidence[p]
			if parent.Root != e.Root {
				return false, errors.New("复核引用了其他提交的版本")
			}
			seq = max(seq, parent.Seq)
		}
		if seq+1 != e.Seq {
			return false, errors.New("证据修订顺序不完整")
		}
	}
	if manifest != nil {
		// 授权覆盖但记录为空代表该分类在这个时间点确实为空，未授权则必须保留本地原件。
		if private && !manifest.Interviews {
			return false, errors.New("学习归档包含超出清单范围的内容")
		}
		actual, err := describeArchive(records, manifest.Interviews)
		if err != nil {
			return false, err
		}
		h, err := syncer.CanonicalHash(actual)
		if err != nil || h != manifestHash {
			return false, errors.New("学习归档数量或摘要与清单不符")
		}
		private = manifest.Interviews
	}
	return private, nil
}

// RestoreSnapshot 接收 ctx、完整记录和内核合入选项，返回已提交条数或首个错误。
// 先预检再单事务替换，保留内置题单、缓存、本机授权和不在本次范围内的面试。中途失败不发布任何变更。
func (a *PracticeAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (result syncer.RestoreResult, failure error) {
	// SQLite 写满可能发生在清理、插入或提交任一阶段。先由下方事务回滚，再统一给出可操作提示。
	// 保留原始错误码供宿主诊断，禁止自动重试整个恢复，以免跨过保护点覆盖新的修改。
	defer func() {
		var sqlite interface{ Code() int }
		if errors.As(failure, &sqlite) && sqlite.Code()&255 == 13 {
			failure = fmt.Errorf("学习恢复未完成，数据库或磁盘空间不足。请释放空间并重新核对保护点后再试：%w", failure)
		}
	}()
	var zero syncer.RestoreResult
	private, err := validateSnapshot(records)
	if err != nil {
		return zero, err
	}
	guard := a.restoreRequest(ctx)
	var cfg PracticeSettings
	if guard != nil {
		// 宿主队列使用自己的连接，必须在开启业务事务前完成核对，避免单连接模式互相等待。
		if guard.checkQueue != nil {
			if err = guard.checkQueue(ctx); err != nil {
				return zero, err
			}
		}
		if cfg, err = a.st.GetPracticeSettings(); err != nil {
			return zero, err
		}
	}
	dispatchMu.Lock()
	defer dispatchMu.Unlock()
	tx, err := a.st.wb.DB().BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	var pending int
	if err = tx.QueryRow("SELECT count(*) FROM practice_pending").Scan(&pending); err != nil {
		return zero, err
	}
	if pending > 0 {
		return zero, errors.New("学习记录尚未完成同步登记，请稍后恢复")
	}
	writer := NewPracticeAdapter(&Store{wb: a.st.wb, tx: tx})
	records, original, err := guard.planWrite(writer.st, cfg, records, private)
	if err != nil {
		return zero, err
	}
	// 恢复不携带通知权限，也不重置本机限频流水，避免回滚导致同一条通知再次发送。
	statements := []string{
		// 本机任务不能在恢复后继续处理已替换的材料。与恢复同事务取消未结束任务，失败回滚则保留原进度。
		// 原库的临时执行许可不得带到恢复后的资料，清理与正式恢复在同一事务，失败时一并回滚。
		"DELETE FROM practice_chapter_jobs", "DELETE FROM practice_review_doubts",
		`UPDATE practice_report_jobs SET body=json_set(body,'$.state','cancelled','$.reason','恢复学习数据后已取消') WHERE json_extract(body,'$.state') NOT IN ('done','cancelled')`,
		// 恢复旧记录不能恢复旧的来源许可，即使原修订号恰好相同也必须逐项重新授权。
		"DELETE FROM practice_memory_grants", "DELETE FROM practice_navigation", "DELETE FROM practice_relations", "DELETE FROM practice_share_receipts", "DELETE FROM practice_growth_removed", "DELETE FROM practice_subject", "DELETE FROM practice_language", "DELETE FROM practice_lab", "DELETE FROM practice_research", "DELETE FROM practice_card_receipts", "DELETE FROM practice_material_batches", "DELETE FROM practice_materials",
		"DELETE FROM practice_report_edits", "DELETE FROM practice_reports",
		"DELETE FROM practice_tutor_budgets", "DELETE FROM practice_advice_rules", "DELETE FROM practice_advice_grant",
		"DELETE FROM practice_attempts", "DELETE FROM practice_drafts", "DELETE FROM practice_answers", "DELETE FROM practice_problem_flags",
		"DELETE FROM practice_lists WHERE kind='custom'", "DELETE FROM practice_decks", "DELETE FROM practice_goals", "DELETE FROM practice_study_events", "DELETE FROM practice_review_policies", "DELETE FROM practice_review_breaks", "DELETE FROM practice_evidence", "DELETE FROM practice_drills",
	}
	// 普通归档不得清除本机未授权的面试回答、系统设计及其学习历史。
	if private {
		statements = append(statements, "DELETE FROM practice_library", "DELETE FROM practice_relearn", "DELETE FROM practice_review_voids", "DELETE FROM practice_interview_messages", "DELETE FROM practice_interviews", "DELETE FROM practice_card_reviews", "DELETE FROM practice_cards")
	} else {
		statements = append(statements, "DELETE FROM practice_library WHERE sensitive=0", "DELETE FROM practice_relearn WHERE card_id NOT IN (SELECT id FROM practice_cards WHERE source_kind='interview')", "DELETE FROM practice_review_voids WHERE card_id NOT IN (SELECT id FROM practice_cards WHERE source_kind='interview')", "DELETE FROM practice_card_reviews WHERE card_id NOT IN (SELECT id FROM practice_cards WHERE source_kind='interview')", "DELETE FROM practice_cards WHERE source_kind!='interview'")
	}
	for _, q := range statements {
		if _, err = tx.Exec(q); err != nil {
			return zero, err
		}
	}
	count := 0
	for _, r := range records {
		if r.Deleted || r.EntityType == "archive" {
			continue
		}
		// 同步协议中的先后决策不适用于快照。复用底层写入，但先核对实体没有撞上内置或保留记录。
		if r.EntityType == doubtKind || r.EntityType == libraryEntity || r.EntityType == "relearn" || r.EntityType == "review_void" || r.EntityType == "list" || r.EntityType == "card" || r.EntityType == "card_review" {
			if cur, e := writer.exportOne(ctx, r.EntityType, r.EntityID, syncer.ExportOpts{}); e != nil {
				return zero, e
			} else if cur != nil {
				return zero, errors.New("快照与本机保留记录标识冲突")
			}
		}
		if r.EntityType == "tutor_memory" {
			_, err = writer.st.applyMemory(r, true)
		} else if r.EntityType == "settings" {
			var cfg PracticeSettings
			if err = json.Unmarshal(r.Payload, &cfg); err == nil {
				err = writer.st.SyncSavePracticeSettings(cfg)
			}
		} else {
			var result syncer.ApplyResult
			result, err = writer.apply(ctx, r, nil, opts)
			if err == nil && !result.Applied {
				err = errors.New("记录未写入")
			}
		}
		if err != nil {
			return zero, fmt.Errorf("恢复 %s/%s 失败：%w", r.EntityType, r.EntityID, err)
		}
		count++
	}
	// 不覆盖未授权的面试卡片。若其原牌组不在这份备份中，保留可访问性并归入默认牌组。
	if !private {
		if _, err = tx.Exec("UPDATE practice_cards SET deck_id='default' WHERE source_kind='interview' AND deck_id NOT IN (SELECT id FROM practice_decks)"); err != nil {
			return zero, err
		}
	}
	// 恢复本身不代表重新授权，旧页面的版本也必须失效。保留身份绑定，避免换账号接管历史。
	if _, err = tx.Exec("UPDATE practice_memory_access SET enabled=0,exchange=0,backup=0,revision=lower(hex(randomblob(16)))"); err != nil {
		return zero, err
	}
	if err = guard.registerLocal(writer.st, original); err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	// 切换快照后，原编辑链已失效。仅在主库提交成功后清理可再生缓存，缓存故障不回滚已完成的恢复。
	if cache := a.st.cacheDB(); cache != nil {
		_, _ = cache.Exec("DELETE FROM practice_draft_ancestor")
	}
	// 恢复前确认的价格和额度不可复用。本机记账身份和消费流水不由快照替换。
	if a.invalidateBudget != nil {
		a.invalidateBudget()
	}
	if a.invalidateMemory != nil {
		a.invalidateMemory()
	}
	return syncer.RestoreResult{Restored: count}, nil
}
