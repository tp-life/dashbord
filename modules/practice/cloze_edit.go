// 填空卡编辑使用现有卡片同步、快照和刷新通道。对照表仅供本次编辑，不存入用户数据或同步队列。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/google/uuid"
)

// clozeRequest 保留打开编辑器时的原卡和本次草案。确认值绑定两者，避免把旧预览误用于下一次输入。
type clozeRequest struct {
	Base    PracticeCard `json:"base"`
	Draft   PracticeCard `json:"draft"`
	Confirm string       `json:"confirm"`
}

// clozePreview 在同一快照中列出各编号有效评分数。旧格式不能解析时仍保留总数，评分不随拆分复制。
type clozePreview struct {
	domain.ClozeEdit
	Reviews map[int]int `json:"reviews"`
	Total   int         `json:"total"`
	Confirm string      `json:"confirm"`
}

// checkClozeBase 接收原卡和草案请求，返回仅应用可编辑字段的副本。需在调用者事务内读取当前版本，冲突或牌组失效时结束本次操作。
func (s *Store) checkClozeBase(req clozeRequest) (PracticeCard, error) {
	old, err := s.GetPracticeCard(req.Base.ID)
	if err != nil {
		return PracticeCard{}, err
	}
	// 同步字段时钟精度高于更新时间。只比较便携字段，避免单纯刷新本机更新时间让有效草案过期。
	// 空字段时钟在 JSON 响应中被省略，按相同的零值比较旧库记录。
	if len(old.FieldTS) == 0 {
		old.FieldTS = nil
	}
	if old.Status == "withdrawn" || !reflect.DeepEqual(toCardPayload(*old), toCardPayload(req.Base)) {
		return PracticeCard{}, errors.New("原卡已变更或已收回，请保留草稿并重新打开卡片核对")
	}
	next := *old
	next.Front, next.Back, next.Kind = strings.TrimSpace(req.Draft.Front), req.Draft.Back, req.Draft.Kind
	next.DeckID, next.Status, next.Tags = req.Draft.DeckID, req.Draft.Status, req.Draft.Tags
	if next.DeckID != old.DeckID {
		if _, err = s.GetPracticeDeck(next.DeckID); err != nil {
			return PracticeCard{}, errors.New("请选择有效的目标牌组")
		}
	}
	return next, nil
}

// previewCloze 接收请求上下文、草案、领域判定与确认值，返回编号变化和有效评分计数或查询错误。只读事务不持有跨请求锁，也不写同步意图。
func (s *Store) previewCloze(ctx context.Context, req clozeRequest, plan domain.ClozeEdit, confirm string) (*clozePreview, error) {
	tx, err := s.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	unit := &Store{wb: s.wb, tx: tx}
	if _, err = unit.checkClozeBase(req); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT cloze,count(*) FROM practice_card_reviews r
 WHERE card_id=? AND NOT EXISTS(SELECT 1 FROM practice_review_voids v WHERE v.id=r.id) GROUP BY cloze`, req.Base.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	view := &clozePreview{ClozeEdit: plan, Reviews: map[int]int{}, Confirm: confirm}
	for rows.Next() {
		var n, count int
		if err = rows.Scan(&n, &count); err != nil {
			return nil, err
		}
		view.Reviews[n] = count
		view.Total += count
	}
	return view, rows.Err()
}

// saveCloze 接收编辑请求、服务端复算的方案、动作和稳定拆分标识，返回已保存的卡或错误。写入、原卡核对和同步登记共用事务。
// 评分始终属于原编号，因此确认期间新到的评分不需要迁移或阻塞编辑。
func (s *Store) saveCloze(req clozeRequest, plan domain.ClozeEdit, action, confirm string) (*PracticeCard, error) {
	// 回调接收事务仓储，返回卡片和错误。只对“另存”分配新身份，保留真实来源，避免面试卡变成可公开导出的普通卡。
	return localWrite(s, func(unit *Store) (*PracticeCard, error) {
		next, err := unit.checkClozeBase(req)
		if err != nil {
			return nil, err
		}
		if action == "split" {
			// 两端离线作出相同拆分时使用同一卡号。重复提交只能取回同内容副本，不能覆盖其后续编辑。
			next.ID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("practice/cloze/split/v1/"+confirm)).String()
			next.CreatedAt, next.UpdatedAt, next.FieldTS = 0, 0, nil
			existing, lookupErr := unit.GetPracticeCard(next.ID)
			if lookupErr == nil {
				next.CreatedAt, next.FieldTS = existing.CreatedAt, existing.FieldTS
				if !reflect.DeepEqual(toCardPayload(*existing), toCardPayload(next)) {
					return nil, errors.New("此草案已经拆分并有后续更改，请刷新卡片列表")
				}
				return existing, nil
			}
			if !errors.Is(lookupErr, ErrNotFound) {
				return nil, lookupErr
			}
		} else {
			next.Front = plan.Preserved
		}
		return unit.saveCardInTransaction(next)
	})
}

// handleClozeEdit 接收 HTTP 响应、请求、路径卡号和动作字符串，无返回值。只允许核对、按原编号保留、另存三种动作，校验或并发冲突直接返回错误。
func (m *Module) handleClozeEdit(w http.ResponseWriter, r *http.Request, id, action string) {
	w.Header().Set("Cache-Control", "private, no-store")
	var req clozeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || id == "" || req.Base.ID != id || req.Draft.ID != id {
		writeJSON(w, 400, map[string]string{"error": "缺少原卡或编辑草案"})
		return
	}
	d := req.Draft
	if (req.Base.Kind != "cloze" && d.Kind != "cloze") || (d.Kind != "cloze" && d.Kind != "qa" && d.Kind != "concept") ||
		(d.Status != "active" && d.Status != "pending" && d.Status != "suspended" && d.Status != "mastered") || strings.TrimSpace(d.Front) == "" || d.DeckID == "" {
		writeJSON(w, 400, map[string]string{"error": "请核对填空卡的类型、正面、状态和牌组"})
		return
	}
	plan, err := domain.PlanClozeEdit(req.Base.Kind, req.Base.Front, d.Kind, d.Front)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	// 只取原卡版本和可编辑内容生成确认值，不依赖本机更新时间、预览时评分次数或用户伪造的来源字段。
	_, confirm := marshalAndHash([]any{id, toCardPayload(req.Base), d.Kind, strings.TrimSpace(d.Front), d.Back, d.DeckID, d.Status, d.Tags})
	if confirm == "" {
		writeJSON(w, 400, map[string]string{"error": "无法核对卡片版本，请刷新后重试"})
		return
	}
	changed := plan.Preserved != strings.TrimSpace(d.Front)
	if action == "check" && changed {
		view, err := m.Store.previewCloze(r.Context(), req, plan, confirm)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"preview": view})
		return
	}
	if action != "check" && (!changed || req.Confirm != confirm || (action != "split" && (action != "preserve" || plan.Preserved == ""))) {
		writeJSON(w, 409, map[string]string{"error": "请重新核对挖空变化后再确认"})
		return
	}
	card, err := m.Store.saveCloze(req, plan, action, confirm)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]any{"card": card})
}
