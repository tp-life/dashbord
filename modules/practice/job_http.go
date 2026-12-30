// 岗位面试只在本人确认保存后接收完整复盘。沿用面试专属授权和消息归档，临时题目、材料与本页计时器不进入持久化层。
package practice

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// handleJobReview 接收 HTTP 响应和请求，无返回值。打开时只返回身份及当前授权。保存时严格检查字段并再次核对授权，任何错误保留页面输入。
func (m *Module) handleJobReview(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	if r.Method == http.MethodGet {
		// 单次读取学习偏好无需写锁。只显示本机授权，不自动继承其他设备上的选择。
		cfg, err := m.Store.GetPracticeLocalSettings()
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "无法核对本机面试授权"})
			return
		}
		writeJSON(w, 200, map[string]any{"scope": scope, "sync": cfg.InterviewSync, "backup": cfg.InterviewBackup})
		return
	}
	var in struct {
		domain.JobReview
		Sync   *bool `json:"sync"`
		Backup *bool `json:"backup"`
	}
	// 十六轮可各带一张本人编辑的候选卡。上限覆盖问答和卡面，音频数据不属于此接口。
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.Sync == nil || in.Backup == nil {
		writeJSON(w, 400, map[string]string{"error": "复盘字段或长度无效，请勿提交材料原文"})
		return
	}
	if err := in.Validate(); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	now := m.now().UTC().Truncate(time.Second)
	if !m.checkReviewAccess(w, *in.Sync, *in.Backup) {
		return
	}
	// 事务回调接收绑定连接的存储，返回整份复盘或错误。面试与所有消息共同提交，禁止仅保存部分轮次。
	saved, err := localWrite(m.Store, func(unit *Store) (*PracticeInterview, error) {
		return unit.appendJobReview(in.JobReview, now)
	})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}

// appendJobReview 接收已校验复盘和提交时间，返回已保存的普通面试及所有问答。整个操作复用外层写事务，不加第二把锁。
// 每个问题和回答使用独立稳定编号。同步时间只保留秒，在同一秒内按编号前缀保留原始轮次，不依赖设备时钟排序。
func (s *Store) appendJobReview(in domain.JobReview, now time.Time) (*PracticeInterview, error) {
	if s.tx == nil {
		return nil, errors.New("保存复盘需要事务")
	}
	start := now.Add(-time.Duration(in.Seconds) * time.Second)
	scores, _ := json.Marshal(in.Ratings)
	iv := PracticeInterview{ID: in.ID, Kind: "job", Topic: in.Title(), Stage: in.Style, Status: "finished", StartedAt: start, FinishedAt: &now, UpdatedAt: now.Unix(), Report: in.Summary(), WeakTags: in.Weak, ScoresJSON: string(scores)}
	var msgs []InterviewMessage
	ns, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, errors.New("无效的面试编号")
	}
	at := start
	for i, turn := range in.Turns {
		question := fmt.Sprintf("第 %d 轮 · %s\n%s", i+1, turn.Topic, turn.Prompt)
		answer := fmt.Sprintf("用时 %d 秒\n%s", turn.Seconds, turn.AnswerText())
		for k, text := range []string{question, answer} {
			role := "assistant"
			if k == 1 {
				role = "user"
				at = at.Add(time.Duration(turn.Seconds) * time.Second)
			}
			order := byte(i*2 + k)
			key := uuid.NewSHA1(ns, []byte{order})
			key[0] = order
			msgs = append(msgs, InterviewMessage{ID: key.String(), InterviewID: in.ID, Role: role, Content: text, CreatedAt: at})
		}
	}
	// 同号重试只能取得完全一致的原复盘。避免丢失响应后生成重复消息，也不能借操作号改写历史。
	existing, err := s.GetPracticeInterview(in.ID)
	if err == nil {
		conflict := errors.New("该编号已用于另一份面试，请在历史中核对")
		if existing.Kind != "job" || existing.Topic != iv.Topic || existing.Report != iv.Report || existing.ScoresJSON != iv.ScoresJSON || !slices.Equal(existing.WeakTags, iv.WeakTags) || len(existing.Messages) != len(msgs) {
			return nil, conflict
		}
		for i, m := range msgs {
			old := existing.Messages[i]
			if old.ID != m.ID || old.Role != m.Role || old.Content != m.Content {
				return nil, conflict
			}
		}
		if err = s.saveJobCandidates(ns, in.Cards, true); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err = s.SyncUpsertPracticeInterview(iv); err != nil {
		return nil, err
	}
	s.recordSyncChange("interview", iv.ID, false)
	for _, msg := range msgs {
		// 若乱序同步先送来了同号消息，拒绝覆盖，等父记录到齐后再核对本次重试。
		if _, err = s.GetInterviewMessage(msg.ID); !errors.Is(err, ErrNotFound) {
			return nil, errors.New("面试消息已存在或暂不可读取，请等待同步完成")
		}
		if err = s.SyncUpsertInterviewMessage(msg); err != nil {
			return nil, err
		}
		s.recordSyncChange("interview_msg", msg.ID, false)
	}
	if err = s.saveJobCandidates(ns, in.Cards, false); err != nil {
		return nil, err
	}
	return s.GetPracticeInterview(iv.ID)
}

// saveJobCandidates 接收场次编号、逐轮候选和是否重试，返回保存或比对错误。复用面试写事务及卡片出站钩子，任何冲突都回滚本场新增内容。
// 首次创建必须无同号卡，重试只核对已存在的记录。不能把用户已确认、改写或删去的候选重新置为待确认。
func (s *Store) saveJobCandidates(session uuid.UUID, drafts []domain.JobCardDraft, retry bool) error {
	for _, draft := range drafts {
		id := uuid.NewSHA1(session, []byte(fmt.Sprintf("job-card/%d", draft.Turn))).String()
		front, back := strings.TrimSpace(draft.Front), strings.TrimSpace(draft.Back)
		old, err := s.GetPracticeCard(id)
		if retry {
			if err != nil || old.SourceKind != "interview" || old.SourceID != session.String() || old.Front != front || old.Back != back {
				return errors.New("面试已保存，但待确认卡片已变化，请在历史和卡库中核对")
			}
			continue
		}
		if !errors.Is(err, ErrNotFound) {
			return errors.New("面试候选卡已存在或暂不可读，请先核对卡库")
		}
		_, err = s.saveCardInTransaction(PracticeCard{ID: id, DeckID: DefaultPracticeDeckID, Kind: "qa", Status: "pending", SourceKind: "interview", SourceID: session.String(), Front: front, Back: back})
		if err != nil {
			return err
		}
	}
	return nil
}

// checkReviewAccess 接收响应写入器和本人看到的同步及备份开关，返回当前是否仍可保存。读取失败或授权变化时提示重新核对。
func (m *Module) checkReviewAccess(w http.ResponseWriter, sync, backup bool) bool {
	// 本机授权由内核独立管理，在开始写事务前重新读取，避免单连接宿主自锁。实际同步或备份还会按当时的独立授权筛选。
	cfg, err := m.Store.GetPracticeLocalSettings()
	if err != nil || cfg.InterviewSync != sync || cfg.InterviewBackup != backup {
		writeJSON(w, 409, map[string]string{"error": "本机面试授权已变化，请刷新授权后再确认"})
		return false
	}
	return true
}
