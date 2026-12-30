// 同义合并适配器。影响清单只用于当前核对，不写缓存、同步或备份。重定向和撤销沿用知识关系修订的同步键。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// MergeCards 接收普通卡片评分标识，返回有权展示的卡片摘要或查询错误。同一事务中只查询学习模块的表，已失效的评分不回显卡面。
func (s *Store) MergeCards(ids []string) ([]domain.MergeCard, error) {
	cards := []domain.MergeCard{}
	if len(ids) == 0 {
		return cards, nil
	}
	// 用单一数组参数避免超出 SQLite 绑定变量数量上限。私密面试内容始终不能通过关联查询进入图谱。
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db().Query(`SELECT DISTINCT c.id,substr(c.front,1,64) FROM practice_card_reviews r
 JOIN practice_cards c ON c.id=r.card_id WHERE c.source_kind!='interview'
 AND r.id IN (SELECT value FROM json_each(?)) ORDER BY c.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var card domain.MergeCard
		if err = rows.Scan(&card.ID, &card.Title); err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

// AppendSplitGoal 接收已确认的拆分号 string 和路线修订 domain.Revision，返回写入或同步意图错误。
// 复用合并用例的写事务，无需再次开启事务或加锁。操作号与目标号共同决定修订号，重放同一拆分不会创建第二个版本。
func (s *Store) AppendSplitGoal(operation string, r domain.Revision) error {
	if s.tx == nil {
		return application.GoalConflict("拆分步骤需要与关系一起提交")
	}
	namespace, err := uuid.Parse(operation)
	if err != nil {
		return err
	}
	r.ID = uuid.NewSHA1(namespace, []byte("practice/split/"+r.GoalID)).String()
	if err = s.insertRevision(r); err != nil {
		return err
	}
	kind, key := goalKeys(r)
	s.recordSyncChange(kind, key, false)
	return s.intentErr
}

// handleConceptMerge 接收 HTTP 响应流和请求，无返回值。无确认摘要时只读预览，过期或冲突返回 409，校验失败不产生写入。
func (m *Module) handleConceptMerge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		domain.MergeChoice
		Confirm string `json:"confirm"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(req.ID) != nil {
		writeJSON(w, 400, map[string]string{"error": "合并请求格式无效"})
		return
	}
	at := m.now().Unix()
	if req.Confirm == "" {
		// 预览必须使用独立读事务。通用写事务会冻结旧复习策略，不能让仅查看影响范围的操作产生同步意图。
		tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取合并范围"})
			return
		}
		defer tx.Rollback()
		plan, tag, err := application.ConceptMerge(&Store{wb: m.Store.wb, tx: tx}, req.MergeChoice, "", at, syncer.CanonicalHash)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"impact": plan, "confirm": tag})
		return
	}
	// 仅在写事务中重算摘要并追加修订。返回操作号或事务错误，失败时整体回滚，禁止提交过期预览。
	id, err := localWrite(m.Store, func(unit *Store) (string, error) {
		_, _, err := application.ConceptMerge(unit, req.MergeChoice, req.Confirm, at, syncer.CanonicalHash)
		return req.ID, err
	})
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]string{"id": id})
}
