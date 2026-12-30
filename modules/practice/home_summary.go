// 学习工作台的只读适配器。宿主只管理块标识与布局，目标、知识、档案和报告仍由学习模块独占。
package practice

import (
	"database/sql"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// homeReport 用白名单隔离管理目录的编辑头和回收状态。今后管理页新增私有字段也不会自动出现在工作台。
type homeReport struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Date    string `json:"date"`
	Through string `json:"through"`
}

// homeRows 接收组件种类和规划时刻，返回单个组件所需的只读投影或查询错误。调用者已校验组件且持有同一数据库快照。
// 不在事务里请求外部来源、打开档案正文或调用导师。热力图按档案可见活动计数，避免已移除项或仅用于激励的外部时间进入图中。
func (s *Store) homeRows(part string, now time.Time) (any, error) {
	switch part {
	case "goals":
		goals, err := s.StudyGoals()
		if err != nil {
			return nil, err
		}
		events, err := s.StudyHistory()
		if err != nil {
			return nil, err
		}
		return domain.HomeGoals(goals, events), nil
	case "knowledge":
		return application.ReadHomeKnowledge(s, now)
	case "reports":
		headers, err := s.reportHeaders(3)
		if err != nil {
			return nil, err
		}
		rows := make([]homeReport, 0, len(headers))
		for _, h := range headers {
			rows = append(rows, homeReport{ID: h.ID, Title: h.Title, Kind: h.Kind, Date: h.Date, Through: h.Through})
		}
		return rows, nil
	case "heatmap":
		days, err := s.activityDates(now)
		if err != nil {
			return nil, err
		}
		return domain.HomeDays(now, days), nil
	}
	return nil, sql.ErrNoRows
}

// handleHomeSummary 接收响应和请求，无返回值。未知组件返回 400，身份失效返回 403，查询失败只发出通用提示。
// 每次只为使用者已打开的一个可选组件读取数据。先核对身份，再用短只读事务固定规划时区和学习记录，不需排他锁或写入同步队列。
func (m *Module) handleHomeSummary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	part := q.Get("part")
	switch part {
	case "goals", "knowledge", "heatmap", "reports":
	default:
		writeJSON(w, 400, map[string]string{"error": "无法识别学习组件"})
		return
	}
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	now := m.now()
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err == nil {
		defer tx.Rollback()
		unit := &Store{wb: m.Store.wb, tx: tx}
		at, e := unit.reportClock(now, q.Get("zone"))
		if e == nil {
			rows, e := unit.homeRows(part, at)
			if e == nil && tx.Commit() == nil {
				// 当地次日零点可能相距 23 或 25 小时，交由页面按服务端计算的剩余秒数刷新。
				end := time.Date(at.Year(), at.Month(), at.Day()+1, 0, 0, 0, 0, at.Location())
				writeJSON(w, 200, map[string]any{"items": rows, "zone": at.Location().String(), "refresh_after": max(int64(1), end.Unix()-at.Unix())})
				return
			}
		}
	}
	writeJSON(w, 500, map[string]string{"error": "暂时无法核对学习记录，请重试"})
}
