// 学习快照在同一个 SQLite 事务内读取或切换。请求级归档只携带已授权的记录，避免并发备份改变同步范围。
package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
	records, err := a.snapshot(ctx, sensitive)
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

// ExportAll 接收请求上下文和内核选项，返回本次用途的规范化记录或读取错误。学习数据不含可携带凭据。
func (a *PracticeAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if frozen, ok := ctx.Value(archiveKey{a}).([]syncer.ChangeRecord); ok {
		return frozen, ctx.Err()
	}
	if err := a.st.flushPending(); err != nil {
		return nil, err
	}
	cfg, err := a.st.GetPracticeLocalSettings()
	if err != nil {
		return nil, err
	}
	return a.snapshot(ctx, cfg.InterviewSync)
}

// snapshot 接收 ctx 和是否包含面试（bool），返回同一读取版本的所有实体，错误时不返回半份快照。
// 先在事务外读取旧版偏好，再优先采用事务内新值。升级后不再写旧键，避免并发修改被旧值覆盖。
func (a *PracticeAdapter) snapshot(ctx context.Context, sensitive bool) ([]syncer.ChangeRecord, error) {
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
	return out, tx.Commit()
}

// restricted 判断 kind（实体类型）、id（稳定键）、payload（原始消息）及删除标记 deleted是否涉及面试原文或衍生卡片。
// 返回敏感标记及解码、查询错误。评分随卡片一起隔离，防止仅凭评分重建私人面试活动。
func (s *Store) restricted(kind, id string, payload json.RawMessage, deleted bool) (bool, error) {
	switch kind {
	case "interview", "interview_msg":
		return true, nil
	case "card", "card_review":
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
		if kind == "card_review" {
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
			return kind == "card_review", nil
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
		for i := range frozen {
			if frozen[i].EntityType == kind && frozen[i].EntityID == id {
				return &frozen[i], nil
			}
		}
		return nil, nil
	}
	rec, err := a.exportOne(ctx, kind, id, opts)
	if err != nil || rec == nil {
		return rec, err
	}
	local, err := a.st.GetPracticeLocalSettings()
	if err != nil {
		return nil, err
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
	private := false
	var manifest *archiveManifest
	var manifestHash string
	for _, r := range records {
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
		case "attempt", "flag", "draft", "answer", "deck", "card", "card_review", "list", "goal", "revision":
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
		case "revision":
			parents[[2]string{"goal", ref.Goal}] = true
		case "card_review":
			parents[[2]string{"card", ref.Card}] = true
		case "interview_msg":
			parents[[2]string{"interview", ref.Interview}] = true
		case "card":
			if ref.Source == "interview" {
				private = true
			}
			if ref.Deck != "" && ref.Deck != DefaultPracticeDeckID {
				parents[[2]string{"deck", ref.Deck}] = true
			}
		}
	}
	if !seen[[2]string{"settings", "practice"}] || !seen[[2]string{"deck", DefaultPracticeDeckID}] {
		return false, errors.New("学习快照缺少偏好或默认牌组，已停止恢复")
	}
	for k := range parents {
		if !seen[k] {
			return false, fmt.Errorf("学习快照缺少关联的 %s", k[0])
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
func (a *PracticeAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var zero syncer.RestoreResult
	private, err := validateSnapshot(records)
	if err != nil {
		return zero, err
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
	statements := []string{
		"DELETE FROM practice_attempts", "DELETE FROM practice_drafts", "DELETE FROM practice_answers", "DELETE FROM practice_problem_flags",
		"DELETE FROM practice_lists WHERE kind='custom'", "DELETE FROM practice_decks", "DELETE FROM practice_goals",
	}
	if private {
		statements = append(statements, "DELETE FROM practice_interview_messages", "DELETE FROM practice_interviews", "DELETE FROM practice_card_reviews", "DELETE FROM practice_cards")
	} else {
		statements = append(statements, "DELETE FROM practice_card_reviews WHERE card_id NOT IN (SELECT id FROM practice_cards WHERE source_kind='interview')", "DELETE FROM practice_cards WHERE source_kind!='interview'")
	}
	for _, q := range statements {
		if _, err = tx.Exec(q); err != nil {
			return zero, err
		}
	}
	writer := NewPracticeAdapter(&Store{wb: a.st.wb, tx: tx})
	count := 0
	for _, r := range records {
		if r.Deleted || r.EntityType == "archive" {
			continue
		}
		// 同步协议中的先后决策不适用于快照。复用底层写入，但先核对实体没有撞上内置或保留记录。
		if r.EntityType == "list" || r.EntityType == "card" || r.EntityType == "card_review" {
			if cur, e := writer.exportOne(ctx, r.EntityType, r.EntityID, syncer.ExportOpts{}); e != nil {
				return zero, e
			} else if cur != nil {
				return zero, errors.New("快照与本机保留记录标识冲突")
			}
		}
		if r.EntityType == "settings" {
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
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return syncer.RestoreResult{Restored: count}, nil
}
