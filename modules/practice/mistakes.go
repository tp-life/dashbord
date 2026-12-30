// 错题查询由作答历史重放，修订归因只更新原作答及其同步意图，无需单独的缓存表。
package practice

import (
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// fact 无参数，返回作答的评估输入。按同步协议统一到 UTC 秒，移除代码、笔记、AI 点评和凭据，无异常。
func (a PracticeAttempt) fact() domain.AttemptFact {
	return domain.AttemptFact{Retest: a.Mode == "retest", ID: a.ID, Slug: a.Slug, At: a.FinishedAt.UTC().Unix(), Grade: a.Grade, Hints: a.HintsUsed, Answer: a.UsedAnswer, Assessment: a.Assessment}
}

// handleMistakes 接收 HTTP 写入器 w 和请求 r，无返回值。旧调用只读取算法，显式请求分组才重放专项和知识证据。
// 三类数据必须来自同一只读事务，避免刚撤回的证据仍挂在旧组。缓存题名在事务结束后读取，缺失时使用稳定题号。
func (m *Module) handleMistakes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 规划时钟需要从主库读取用户设置。先在事务外取值，防止单连接数据库在事务内等待自己释放连接。
	at := m.now().UTC()
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	attempts, err := unit.attemptFacts(r.URL.Query().Get("groups") == "1")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	now := at.Unix()
	facts := make([]domain.AttemptFact, 0, len(attempts))
	unverified, independent, future := 0, 0, 0
	for _, f := range attempts {
		if f.At > now {
			future++
			continue
		}
		facts = append(facts, f)
		if f.Independent() {
			independent++
		}
		if f.Assessment == nil || f.Assessment.Run == nil || f.Assessment.Run.Samples == 0 {
			unverified++
		}
	}
	items := domain.Mistakes(facts, now)
	result := map[string]any{"items": items, "total": len(facts), "independent": independent, "unverified": unverified, "future": future}
	if r.URL.Query().Get("groups") == "1" {
		history, err := unit.EvidenceHistory("")
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		board, err := unit.DrillBoard()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		targets, err := unit.conceptTargets(history)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		board.ResolveReviews(history, at)
		result["index"] = domain.GroupMistakes(items, board, history, now)
		result["targets"] = targets
	}
	if err = tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 只使用已有题库标签推荐专题。标签属于可重建缓存，未拉取题库的设备仍可手动选择。
	tags := map[string][]string{}
	titles := map[string]string{}
	for _, item := range items {
		titles[item.Slug] = item.Slug
	}
	problems, _ := m.Store.ListPracticeProblems()
	for _, p := range problems {
		if _, ok := titles[p.Slug]; !ok {
			continue
		}
		if len(p.Tags) > 0 {
			tags[p.Slug] = p.Tags
		}
		if p.TitleCN != "" {
			titles[p.Slug] = p.TitleCN
		} else if p.Title != "" {
			titles[p.Slug] = p.Title
		}
	}
	result["titles"] = titles
	result["tags"] = tags
	writeJSON(w, 200, result)
}

// SetAttemptCause 接收作答标识、操作号及错因分类，返回无效输入、记录缺失或存储错误。
// 同一写事务读取修订序号并追加，SQLite 的写冲突由事务回滚后交给原操作重试，避免覆盖并发点评。
func (s *Store) SetAttemptCause(id, op, kind string) error {
	return s.ReviseAttemptCauses(id, op, kind, nil, nil)
}

// ReviseAttemptCauses 接收作答号 id、操作号 op、主因 kind、次因 more 与观察到的并发版本 heads，返回读取、版本或提交错误。
// 每批分类只在同一写事务内追加一条修订并登记一次原作答的同步意图，防止其他设备看到分步拆分的中间结果。
func (s *Store) ReviseAttemptCauses(id, op, kind string, more, heads []string) error {
	// 写闭包接收当前事务仓储 unit，返回并发冲突和存储错误。回滚保留原错因和原评分。
	return s.write(func(unit *Store) error {
		a, err := unit.GetPracticeAttempt(id)
		if err != nil {
			return err
		}
		next, err := a.Assessment.ReviseCauses(op, kind, more, heads)
		if err != nil || next == a.Assessment {
			return err
		}
		a.Assessment = next
		if err = unit.SyncUpsertPracticeAttempt(*a); err != nil {
			return err
		}
		unit.recordSyncChange("attempt", id, false)
		return nil
	})
}

// handleCause 接收响应及包含操作号、分类的请求，无返回值。目标作答被删除时返回 404，不重新创建历史。
func (m *Module) handleCause(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Operation string   `json:"operation"`
		Kind      *string  `json:"kind"`
		More      []string `json:"more"`
		Heads     []string `json:"heads"`
	}
	// 清空需要显式提交空字符串。字段拼错或带有尾随对象时拒绝，防止误把空值当作撤销。
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Kind == nil || uuid.Validate(body.Operation) != nil {
		writeJSON(w, 400, map[string]string{"error": "归因请求无效"})
		return
	}
	if err := m.Store.ReviseAttemptCauses(chi.URLParam(r, "id"), body.Operation, *body.Kind, body.More, body.Heads); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]bool{"saved": true})
}
