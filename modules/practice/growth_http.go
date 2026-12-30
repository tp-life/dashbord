// 成长查询以工作区身份隔离。查询、对比及删除预览均不生成新的学习事实，确认时在写事务内再次核对范围和内容。
package practice

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/domain"
)

// growthCommand 中范围必须来自当前页面，只有首次打开时才允许默认到本年。两类删除不能互换预览凭据。
type growthCommand struct {
	// 仅由首次只读导航设置，不接受写入请求携带额外的日期条件。
	Day    string             `json:"-"`
	Action string             `json:"action"`
	Filter domain.GrowthScope `json:"filter"`
	Group  string             `json:"group"`
	Mode   string             `json:"mode"`
	Token  string             `json:"token"`
	Offset int                `json:"offset"`
	Zone   string             `json:"zone"`
}

// growthSide 仅在用户明确选择同一项目或题目后暴露首末原文，普通列表不返回任何操作正文。
type growthSide struct {
	Row  domain.GrowthRow `json:"row"`
	Text string           `json:"text"`
}

// growthCompare 接收范围内记录与对比组摘要，返回首末成果或找不到可比记录的错误。算法代码仅按两个端点延迟读取。
func (s *Store) growthCompare(rows []domain.GrowthRow, group string) (any, error) {
	var pair []growthSide
	for _, r := range rows {
		if group == "" || r.Group != group {
			continue
		}
		side := growthSide{Row: r, Text: r.Body}
		if len(pair) < 2 {
			pair = append(pair, side)
		} else {
			pair[1] = side
		}
	}
	if len(pair) != 2 {
		return nil, errors.New("所选范围内需要至少两次同题或同项目记录")
	}
	for i, v := range pair {
		if v.Row.Kind == "lab" {
			revisions, err := s.LabRows("", v.Row.ID)
			if err != nil || len(revisions) != 1 {
				return nil, errors.New("项目版本已失效")
			}
			pair[i].Text = revisions[0].GrowthText()
		}
		if v.Row.Kind == "attempt" {
			a, err := s.GetPracticeAttempt(v.Row.ID)
			if err != nil || a.Deleted || a.Mode == "interview" {
				return nil, errors.New("原作答不可用，请重新选择")
			}
			pair[i].Text = a.Code
			if a.Notes != "" {
				pair[i].Text += "\n\n笔记\n" + a.Notes
			}
		}
	}
	return map[string]any{"first": pair[1], "latest": pair[0]}, nil
}

// growthRemove 接收已验证身份、操作命令、事实快照、当前档案、所选行与时钟，返回影响预览或已移除数量，校验失败不写入。
// 原记录删除只开放已有独立删除能力的算法作答。链式历史只能移出档案，不能破坏其他设备的引用及重放顺序。
func (s *Store) growthRemove(scope string, cmd growthCommand, in domain.GrowthInput, a domain.GrowthArchive, rows []domain.GrowthRow, now time.Time) (any, error) {
	if len(rows) == 0 || len(rows) > 500 || cmd.Mode != "archive" && cmd.Mode != "attempts" || cmd.Mode == "attempts" && cmd.Filter.Kind != "attempt" {
		return nil, errors.New("请选择 1 至 500 条活动，删除算法原记录需先限定为算法作答")
	}
	// 将操作类别、工作区、日期范围和有序记录绑定在同一摘要中。原记录删除还核对完整代码、笔记及后补的评语。
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{"growth-v1", scope, cmd.Mode, cmd.Filter, now.Location().String()}); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return nil, err
		}
		if cmd.Mode == "attempts" {
			v, err := s.GetPracticeAttempt(r.ID)
			if err != nil || v.Deleted || v.Mode == "interview" {
				return nil, errors.New("算法记录已改变，请刷新")
			}
			if err = enc.Encode(v); err != nil {
				return nil, err
			}
		}
	}
	// 确认时从写事务内的当前快照重新推演。即使选中行未改，其他设备新增证据造成汇总变化也须重新预览。
	before, after := in.RemovalImpact(a, rows, now)
	if err := enc.Encode([]domain.GrowthTotals{before, after}); err != nil {
		return nil, err
	}
	// 同一自然日可能有多次学习。即使总数与日期完全相同，也要绑定新的比较端点，防止并发改动后误用旧确认。
	comparisons := a.ComparisonImpacts(rows)
	for _, change := range comparisons {
		if err := enc.Encode([]any{change, change.Binding}); err != nil {
			return nil, err
		}
	}
	token := hex.EncodeToString(h.Sum(nil))
	if cmd.Action == "preview" {
		return map[string]any{"token": token, "comparisons": comparisons, "before": before, "after": after, "from": rows[len(rows)-1].Date, "to": rows[0].Date}, nil
	}
	if cmd.Token != token {
		return nil, errors.New("预览已失效，学习记录或选择有变化，请重新预览")
	}
	// 写入与出站意图共享 localWrite 的事务。SQLite 快照过期或任何一步失败时整批回滚，拒绝部分删除。
	for _, r := range rows {
		if cmd.Mode == "attempts" {
			if err := s.SyncDeletePracticeAttempt(r.ID); err != nil {
				return nil, err
			}
			s.recordSyncChange("attempt", r.ID, true)
		} else {
			result, err := s.applyGrowthMarker(growthMarker(r.Key))
			if err != nil {
				return nil, err
			}
			if result.NotifyChange {
				s.recordSyncChange(growthEntity, r.Key, false)
			}
		}
	}
	return map[string]int{"removed": len(rows)}, nil
}

// growthView 接收工作区、查询指令、服务端时间和获准读取的源码活动时间列表，返回分页视图、对比或删除结果。事务中的统一时区避免跨日或切换设备产生范围偏差。
func (s *Store) growthView(scope string, cmd growthCommand, at time.Time, source []time.Time) (any, error) {
	now, err := s.reportClock(at, cmd.Zone)
	if err != nil {
		return nil, err
	}
	var a domain.GrowthArchive
	var in domain.GrowthInput
	if cmd.Action == "preview" || cmd.Action == "remove" {
		in, err = s.growthInput(now)
		if err == nil {
			a = in.Archive(now)
		}
	} else {
		a, err = s.growthArchive(now)
	}
	if err != nil {
		return nil, err
	}
	if cmd.Action == "open" {
		cmd.Filter.From = now.Format("2006") + "-01-01"
		cmd.Filter.To = now.Format("2006") + "-12-31"
		// 工作台按日进入时仍使用档案原有的范围校验；不允许把无效定位静默回退成年度汇总。
		if cmd.Day != "" {
			cmd.Filter.From = cmd.Day
			cmd.Filter.To = cmd.Day
		}
	}
	rows, err := a.Select(cmd.Filter, now)
	if err != nil {
		return nil, err
	}
	switch cmd.Action {
	case "compare":
		return s.growthCompare(rows, cmd.Group)
	case "preview", "remove":
		return s.growthRemove(scope, cmd, in, a, rows, now)
	case "query", "open":
	default:
		return nil, errors.New("无法识别成长档案操作")
	}
	totals, _ := domain.GrowthStats(rows, now)
	count := map[string]int{}
	for _, r := range rows {
		if r.Group != "" {
			count[r.Group]++
		}
	}
	// 其他设备可能刚移除了末页最后一条。刷新时保留原页，越界则回到最后一个有记录的分页起点。
	// 空集合仍从零开始，避免出现汇总非空而时间线为空的结果。
	offset := max(0, cmd.Offset)
	if offset >= len(rows) {
		offset = max(0, len(rows)-1) / 40 * 40
	}
	page := rows[offset:min(offset+40, len(rows))]
	groups := map[string]int{}
	for _, r := range page {
		if count[r.Group] > 1 {
			groups[r.Group] = count[r.Group]
		}
	}
	data := map[string]any{"scope": scope, "today": now.Format(time.DateOnly), "filter": cmd.Filter, "zone": now.Location().String(), "offset": offset, "rows": page, "groups": groups, "totals": totals, "goals": a.Goals, "concepts": a.Concepts}
	cfg, err := s.GetPracticeSettings()
	if err != nil {
		return nil, err
	}
	if !cfg.HideStreak {
		history, err := s.BreakHistory()
		if err != nil {
			return nil, err
		}
		all, days := domain.GrowthStats(a.Rows, now)
		// 源码模块只提供时间，纳入周进度及连续天数，不构造可删除的伪记录。
		for _, t := range source {
			if !t.After(now) {
				days[t.In(now.Location()).Format(time.DateOnly)]++
			}
		}
		data["rhythm"] = domain.GrowthRhythm(days, now, history, cfg.WeeklyDays, cfg.RestDays)
		data["achievements"] = all
		data["topics"] = a.GrowthTopics()
	}
	return data, nil
}

// handleGrowth 接收 HTTP 响应和请求，无返回值。先完整读取受限请求再开启事务；每次单独验证账号，切换工作区后不复用旧许可。
func (m *Module) handleGrowth(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	cmd := growthCommand{Action: "open", Day: r.URL.Query().Get("day"), Zone: r.URL.Query().Get("zone")}
	if r.Method == http.MethodPost {
		cmd = growthCommand{}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		d.DisallowUnknownFields()
		if d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF || cmd.Action == "open" {
			writeJSON(w, 400, map[string]string{"error": "请核对成长档案查询格式"})
			return
		}
	}
	now := m.now()
	// 按需通过宿主的公开能力获取源码日期，事务中不等待其他模块，也不读取它的存储。
	var source []time.Time
	if cmd.Action == "query" || cmd.Action == "open" {
		if cfg, e := m.Store.GetPracticeSettings(); e == nil && !cfg.HideStreak {
			source = m.codelabActivity()
		}
	}
	var result any
	var err error
	if cmd.Action == "remove" {
		// 在同一写事务重算匹配集，提交成功后才通知其他页面。
		result, err = localWrite(m.Store, func(s *Store) (any, error) { return s.growthView(scope, cmd, now, nil) })
		if err == nil {
			m.emitChanged()
		}
	} else {
		tx, e := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if e != nil {
			writeJSON(w, 500, map[string]string{"error": "暂时无法开启成长档案"})
			return
		}
		defer tx.Rollback()
		result, err = (&Store{wb: m.Store.wb, tx: tx}).growthView(scope, cmd, now, source)
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, result)
}
