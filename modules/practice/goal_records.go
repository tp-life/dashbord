// 学习目标的记录选择与解析。所有来源都来自学习模块，摘要仅用于当前设备核对，不进入目标载荷或跨端备份。
package practice

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
)

// recordQuery 区分按条件浏览与按标识解析。明确传入空列表时不能退化成查询全部记录。
type recordQuery struct {
	Refs   []domain.GoalRecord `json:"refs"`
	Kind   string              `json:"kind"`
	Search string              `json:"search"`
	Offset int                 `json:"offset"`
}

// recordSummary 不携带作答正文、笔记、参考答案与知识点评分。Target 是本模块内部导航参数，客户端按类型选择已知页面。
type recordSummary struct {
	domain.GoalRecord
	At     int64  `json:"at"`
	Title  string `json:"title"`
	Grade  string `json:"grade,omitempty"`
	Target string `json:"target,omitempty"`
	Stamp  string `json:"stamp"`
}

// goalRecordsForReview 接收筛选条件 q，返回可访问记录或查询错误。调用方持有同一读快照或目标写事务。
// 确认保存时按标识查询需要复核的记录。已删除的来源和面试内容不允许间接进入普通目标。
func (s *Store) goalRecordsForReview(q recordQuery) ([]recordSummary, error) {
	wanted := map[string][]string{}
	for _, ref := range q.Refs {
		wanted[ref.Kind] = append(wanted[ref.Kind], ref.ID)
	}
	out := []recordSummary{}
	term := strings.ToLower(strings.TrimSpace(q.Search))
	// appendRow 接收单个来源摘要，按输入关键词过滤后加入候选，无返回值。无法稳定定位的旧数据留在原入口。
	appendRow := func(r recordSummary) {
		if r.GoalRecord.Validate() != nil || !strings.Contains(strings.ToLower(r.Title), term) {
			return
		}
		// 用用户实际核对的摘要绑定选择。所有来源仍从学习模块自己的公开记录集合解析，不允许用旧摘要引用修改后的评级。
		r.Title = truncateRunes(r.Title, 90)
		r.Stamp = domain.SourceStamp(r.GoalRecord, r.At, r.Title, r.Grade, r.Target)
		out = append(out, r)
	}
	// 只有查询条件来自固定表清单。编号使用参数绑定，单次选择最多覆盖一条 200 步路线。
	for _, src := range []struct{ kind, key, query string }{
		{"attempt", "id", `SELECT id,finished_at,slug,grade,slug FROM practice_attempts WHERE deleted=0 AND mode!='interview'`},
		{"card_review", "r.id", `SELECT r.id,r.reviewed_at,CASE WHEN r.cloze>0 OR instr(c.front,'{{c')>0 THEN '填空卡 · 空 '||r.cloze ELSE substr(c.front,1,90) END,r.grade,c.id
   FROM practice_card_reviews r JOIN practice_cards c ON c.id=r.card_id WHERE c.source_kind!='interview' AND NOT EXISTS(SELECT 1 FROM practice_review_voids v WHERE v.id=r.id)`},
		{"session", "id", `SELECT id,json_extract(body,'$.focus.started'),json_extract(body,'$.focus.task.title'),'',id
   FROM practice_study_events WHERE json_type(body,'$.focus')='object'`},
	} {
		if q.Kind != "" && q.Kind != src.kind || q.Refs != nil && len(wanted[src.kind]) == 0 {
			continue
		}
		query := src.query
		var args []any
		if q.Refs != nil {
			ids, err := json.Marshal(wanted[src.kind])
			if err != nil {
				return nil, err
			}
			query += " AND " + src.key + " IN (SELECT value FROM json_each(?))"
			args = append(args, string(ids))
		}
		rows, err := s.db().Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r recordSummary
			r.Kind = src.kind
			var at time.Time
			// 旧版表由驱动按带时区的时间解码。专注事件原本就是 Unix 秒，不能把两者当成同一种 SQLite 时间格式。
			var stamp any = &at
			if src.kind == "session" {
				stamp = &r.At
			}
			if err = rows.Scan(&r.ID, stamp, &r.Title, &r.Grade, &r.Target); err != nil {
				rows.Close()
				return nil, err
			}
			if src.kind != "session" {
				r.At = at.Unix()
			}
			appendRow(r)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		if err = rows.Close(); err != nil {
			return nil, err
		}
	}
	if (q.Kind == "" || q.Kind == "submission") && (q.Refs == nil || len(wanted["submission"]) > 0) {
		board, err := s.DrillBoard()
		if err != nil {
			return nil, err
		}
		// 一份作答可能同时出现在多个离线分支中。只从已交卷分支解析，以作答编号去重，避免重复展示。
		finished := map[string]bool{}
		for _, session := range board.Sessions {
			if session.Current != nil {
				continue
			}
			for _, id := range session.Results {
				finished[id] = true
			}
		}
		for id := range finished {
			a := board.Attempts[id]
			if a == nil || a.Diagnostic || q.Refs != nil && !slices.Contains(wanted["submission"], id) {
				continue
			}
			appendRow(recordSummary{GoalRecord: domain.GoalRecord{Kind: "submission", ID: id}, Title: a.Question.Prompt, Grade: a.Grade, At: a.At, Target: id})
		}
	}
	return out, nil
}

// handleGoalRecords 接收 HTTP 写入器 w 和请求 r，无返回值。批量标识通过请求体传递，不写浏览历史、业务记录或同步意图。
// 读取请求共享短暂的只读事务，出现错误时不将部分结果误标为来源失效。
func (m *Module) handleGoalRecords(w http.ResponseWriter, r *http.Request) {
	var q recordQuery
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || len(q.Refs) > 200 || q.Offset < 0 || len(q.Search) > 480 ||
		q.Kind != "" && !domain.IsGoalRecordKind(q.Kind) {
		writeJSON(w, 400, map[string]string{"error": "请检查学习记录类型、筛选条件与数量"})
		return
	}
	for _, ref := range q.Refs {
		if err := ref.Validate(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "学习记录暂时不可用"})
		return
	}
	defer tx.Rollback()
	rows, err := (&Store{wb: m.Store.wb, tx: tx}).goalRecordsForReview(q)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取历史记录失败，请稍后重试"})
		return
	}
	total := len(rows)
	if q.Refs == nil {
		// 比较两条记录的时间、类型和标识，返回稳定次序，无异常。同秒提交分页也能复现相同顺序。
		slices.SortFunc(rows, func(a, b recordSummary) int {
			return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
		})
		start := min(total, q.Offset)
		rows = rows[start:min(total, start+20)]
	}
	writeJSON(w, 200, map[string]any{"items": rows, "total": total})
}
