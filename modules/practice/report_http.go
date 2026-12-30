// 报告 HTTP 入口只接受范围和所见版本，所有数字由服务端重算。导出不写库，创建笔记需确认限定内容的单次许可。
package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"dashbord/modules/practice/domain"
)

// reportRequest 按用途区分预览、确认、批注、恢复和导出。客户端不能提交自制的报告正文。
type reportRequest struct {
	Action string             `json:"action"`
	ID     string             `json:"id,omitempty"`
	Scope  domain.ReportScope `json:"scope,omitempty"`
	Edit   domain.ReportEdit  `json:"edit,omitempty"`
	Line   int                `json:"line,omitempty"`
	Token  string             `json:"token,omitempty"`
}

// reportOption 是目录中可选择的会话或目标，训练分支使用当次固定版本。选项不返回答案、评语与停点。
type reportOption struct {
	Section   bool           `json:"section,omitempty"`
	ID        string         `json:"id"`
	Title     string         `json:"title"`
	Drill     bool           `json:"drill,omitempty"`
	Completed bool           `json:"completed,omitempty"`
	Nodes     []reportOption `json:"nodes,omitempty"`
}

// reportHeader 是存档目录的轻量信息。回收的报告只提供恢复操作。
type reportHeader struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Date    string   `json:"date"`
	Through string   `json:"through"`
	Title   string   `json:"title"`
	Trashed bool     `json:"trashed"`
	Heads   []string `json:"heads"`
}

// reportCatalog 包含当前可生成的范围和已保存的报告，自动周期冲突由用户主动选择。
type reportCatalog struct {
	Day      domain.Day         `json:"day"`
	Sessions []reportOption     `json:"sessions"`
	Goals    []reportOption     `json:"goals"`
	Reports  []reportHeader     `json:"reports"`
	Schedule domain.ReportField `json:"schedule"`
}

// reportClock 接收宿主当前时间 now 和设备备用时区 zone，返回规划时区下的当前时间或读取错误。
// 首页与报告都在外层只读事务中调用。无确认计划时才采用合法的设备时区，不能将宿主的 Local 标识写入统计范围。
func (s *Store) reportClock(now time.Time, zone string) (time.Time, error) {
	if zone != "" && zone != "Local" && len(zone) <= 80 {
		if loc, err := time.LoadLocation(zone); err == nil {
			now = now.In(loc)
		}
	}
	now, err := s.reviewTime(now)
	if err != nil {
		return time.Time{}, err
	}
	if now.Location().String() == "Local" {
		now = now.UTC()
	}
	return now, nil
}

// reportIndex 接收服务端时间和浏览器的备用时区，返回同一读取事务下的学习目录或错误。优先采用用户已确认的规划时区。
func (s *Store) reportIndex(now time.Time, zone string) (reportCatalog, error) {
	out := reportCatalog{Sessions: []reportOption{}, Goals: []reportOption{}, Reports: []reportHeader{}}
	now, err := s.reportClock(now, zone)
	if err != nil {
		return out, err
	}
	out.Day = domain.Day{Zone: now.Location().String(), Date: now.Format(time.DateOnly)}
	if out.Schedule, err = s.reportField("", "schedule"); err != nil {
		return out, err
	}
	goals, err := s.StudyGoals()
	if err != nil {
		return out, err
	}
	for _, p := range goals {
		if p.Goal.Status == "trashed" || len(p.Conflicts) > 0 {
			continue
		}
		opt := reportOption{ID: p.ID, Title: p.Goal.Title, Completed: p.Goal.Status == "completed"}
		// 旧版单步骤入口继续可选。先列非空目录，再列具体步骤，各自的标识只在本目标内解析。
		for _, part := range p.Goal.Sections() {
			opt.Nodes = append(opt.Nodes, reportOption{ID: part.ID, Title: part.Title, Section: true})
		}
		for _, n := range p.Goal.OrderedNodes() {
			opt.Nodes = append(opt.Nodes, reportOption{ID: n.ID, Title: n.Title})
		}
		out.Goals = append(out.Goals, opt)
	}
	events, err := s.StudyHistory()
	if err != nil {
		return out, err
	}
	sessions, err := domain.ReportSessions(out.Day, events)
	if err != nil {
		return out, err
	}
	for _, v := range sessions {
		out.Sessions = append(out.Sessions, reportOption{ID: v.ID, Title: v.Day.Date + " · 专注 · " + truncateRunes(v.Task.Title, 60), Completed: v.Done})
	}
	board, err := s.DrillBoard()
	if err != nil {
		return out, err
	}
	for _, v := range board.Sessions {
		if len(v.Results) == 0 || v.Set.Mode == "exam" && v.Current != nil && v.Deadline >= now.Unix() {
			continue
		}
		out.Sessions = append(out.Sessions, reportOption{ID: v.Head, Drill: true, Title: time.Unix(v.At, 0).In(now.Location()).Format(time.DateOnly) + " · 训练 · " + truncateRunes(v.Set.Title, 60), Completed: v.Current == nil})
	}
	out.Reports, err = s.reportHeaders(0)
	return out, err
}

// reportHeaders 接收数量上限 limit，零表示完整管理目录，正数只返回可见条目。返回目录及读取或重放错误。
// 必须在调用者的只读事务内同时核对可见性事件和目录，防止同步回收时短暂泄露旧标题。
func (s *Store) reportHeaders(limit int) ([]reportHeader, error) {
	headers := []reportHeader{}
	// 仅查询目录投影和可见性编辑，避免逐行读取整份报告和在打开目录时重算历史。
	edits, err := reportRows[domain.ReportEdit](s, "SELECT body FROM practice_report_edits WHERE field='visibility'")
	if err != nil {
		return nil, err
	}
	visibility := map[string][]domain.ReportEdit{}
	for _, e := range edits {
		visibility[e.Report] = append(visibility[e.Report], e)
	}
	rows, err := s.db().Query("SELECT id,kind,day,through,title FROM practice_reports ORDER BY through DESC,rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h reportHeader
		if err = rows.Scan(&h.ID, &h.Kind, &h.Date, &h.Through, &h.Title); err != nil {
			return nil, err
		}
		field, err := domain.ReplayReportField(visibility[h.ID])
		if err != nil {
			return nil, err
		}
		h.Heads = field.Heads
		h.Trashed = field.Trashed()
		// 工作台不展示已回收、分支不全及删除待核对的报告。工作台响应由专用结构限制字段。
		if limit > 0 && h.Trashed {
			continue
		}
		headers = append(headers, h)
		if limit > 0 && len(headers) == limit {
			break
		}
	}
	return headers, rows.Err()
}

// reportView 是预览和正式版本共用的显示结构。批注独立保存，不被悄然附加到笔记或模型输入。
type reportView struct {
	// 与当前只读快照绑定。普通目录和阅读接口不需要外发核对标识。
	Link   domain.ReportLink  `json:"-"`
	Report domain.StudyReport `json:"report"`
	Memo   domain.ReportField `json:"memo"`
	Saved  bool               `json:"saved"`
}

// viewReport 接收预览范围或历史编号与当前时间，返回历史或重算结果和错误。预览和确认都重查回收状态，不能借重新生成绕过回收。
func (s *Store) viewReport(cmd reportRequest, now time.Time) (reportView, error) {
	var view reportView
	var err error
	if cmd.Action == "preview" || cmd.Action == "save" {
		if err = cmd.Scope.Validate(); err != nil {
			return view, err
		}
		in, err := s.reportInput(cmd.Scope.Day)
		if err != nil {
			return view, err
		}
		// 限时考试中不提供可推断正确与否的即时统计，已完成的历史快照仍可按编号读取。
		if (domain.AdviceContext{Now: now, Drills: in.Drills}).Examining() {
			return view, errors.New("限时考试中，交卷后再生成报告")
		}
		view.Report, err = in.BuildReport(cmd.Scope, now)
		if err != nil {
			return view, err
		}
		if cmd.Action == "save" && view.Report.ID != cmd.ID {
			return view, errors.New("学习数据已经变化，请重新预览后保存")
		}
		if err = s.db().QueryRow("SELECT EXISTS(SELECT 1 FROM practice_reports WHERE id=?)", view.Report.ID).Scan(&view.Saved); err != nil {
			return view, err
		}
	} else {
		view.Saved = true
		view.Report, err = s.storedReport(cmd.ID, false)
		if err != nil {
			return view, err
		}
	}
	if view.Saved {
		v, err := s.reportField(view.Report.ID, "visibility")
		if err != nil {
			return view, err
		}
		view.Link = v.Link(view.Report.ID)
		if v.Trashed() {
			return view, errors.New("该版本在回收站，请先恢复")
		}
	}
	view.Memo, err = s.reportField(view.Report.ID, "memo")
	return view, err
}

// markdownText 接收本地文字，返回转义后的单行 Markdown 文本，无错误。禁止题目和用户标题变成图片、链接、HTML 或新段落。
func markdownText(input string) string {
	var out strings.Builder
	for _, r := range strings.Join(strings.Fields(input), " ") {
		if strings.ContainsRune("\\`*_{}[]<>()#+-.!|~&:", r) {
			out.WriteRune('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

// reportMarkdown 接收已核对的报告，返回可预览的完整 Markdown。仅使用保存的学习摘要，不读取或转发批注、外部正文与引用地址。
func reportMarkdown(v domain.StudyReport) string {
	var b strings.Builder
	period := v.Scope.Day.Date + " 至 " + v.Through
	if v.Scope.Goal != "" {
		period = "截至 " + v.Through
	}
	fmt.Fprintf(&b, "# %s\n\n统计日期 %s · %s · 版本 %s\n\n", markdownText(v.Title), period, markdownText(v.Scope.Day.Zone), v.Version[:12])
	p := v.Stats
	fmt.Fprintf(&b, "专注 %d 分 %d 秒，完成 %d / %d 次专注会话。独立通过 %d / %d 次作答，需补弱 %d 次，待核对 %d 次。卡片复习 %d 次，忘记 %d 次。\n\n", p.Seconds/60, p.Seconds%60, p.Finished, p.Sessions, p.Passed, p.Attempts, p.Weak, p.Pending, p.Recalls, p.Forgotten)
	if x := v.Previous; x != nil {
		fmt.Fprintf(&b, "上期专注 %d 分钟，独立通过 %d / %d 次作答，需补弱 %d 次。\n\n", x.Seconds/60, x.Passed, x.Attempts, x.Weak)
	}
	for _, group := range []string{"成果", "待处理", "目标进度", "能力变化", "验收与覆盖", "方法建议"} {
		written := false
		for _, line := range v.Lines {
			if line.Group != group {
				continue
			}
			if !written {
				fmt.Fprintf(&b, "## %s\n\n", group)
				written = true
			}
			fmt.Fprintf(&b, "- %s\n", markdownText(line.Text))
		}
		if written {
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "## 下一步\n\n%s\n", markdownText(v.Next))
	return b.String()
}

// reportRead 接收请求上下文、命令、时间与备用时区，返回只读投影或错误。事务在跨模块调用前关闭，避免占用宿主数据库连接。
func (m *Module) reportRead(ctx context.Context, cmd reportRequest, now time.Time, zone string) (any, error) {
	tx, err := m.Store.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	s := &Store{wb: m.Store.wb, tx: tx}
	if cmd.Action == "index" {
		return s.reportIndex(now, zone)
	}
	v, err := s.viewReport(cmd, now)
	if err != nil {
		return nil, err
	}
	if cmd.Action == "reference" {
		if cmd.Line < 0 || cmd.Line >= len(v.Report.Lines) {
			return nil, errors.New("请选择报告中的有效引用")
		}
		line := v.Report.Lines[cmd.Line]
		targets, err := s.conceptTargets(nil)
		if err != nil {
			return nil, err
		}
		target := targets[line.Concept]
		if target == nil || !target.Available || !slices.Contains(target.Scenes, line.Scene) {
			return nil, errors.New("该知识点或场景已失效，历史摘要仍可查阅")
		}
		return map[string]string{"concept": target.ID, "scene": line.Scene}, nil
	}
	return v, nil
}

// reportCommand 接收 HTTP 请求和已解码命令，返回目录、展示结果或操作错误。确认后重新计算数据版本，写入成功才刷新其他页面。
func (m *Module) reportCommand(r *http.Request, cmd reportRequest) (any, error) {
	now := m.now()
	if cmd.Action == "save" || cmd.Action == "edit" {
		// 传入同一次写事务的仓储，返回新增标志或冲突错误。只登记用户最终确认的内容。
		changed, err := localWrite(m.Store, func(s *Store) (bool, error) {
			if cmd.Action == "edit" {
				return s.editReport(cmd.Edit, now)
			}
			v, err := s.viewReport(cmd, now)
			if err != nil {
				return false, err
			}
			if v.Report.Empty {
				return false, errors.New("暂无可保存的学习记录")
			}
			return s.persistReport(makeRec("report", v.Report.ID, v.Report))
		})
		if err != nil {
			return nil, err
		}
		if changed {
			if cmd.Action == "edit" && cmd.Edit.Field == "visibility" {
				m.tutorGate.RecheckReports(m.Store)
			}
			m.emitChanged()
		}
		return map[string]bool{"saved": true}, nil
	}
	if !slices.Contains([]string{"index", "preview", "read", "reference", "markdown", "prepare_note", "note", "follow"}, cmd.Action) {
		return nil, errors.New("未知报告操作")
	}
	result, err := m.reportRead(r.Context(), cmd, now, r.URL.Query().Get("zone"))
	if err != nil {
		return nil, err
	}
	if cmd.Action == "index" || cmd.Action == "reference" || cmd.Action == "preview" || cmd.Action == "read" {
		return result, nil
	}
	v := result.(reportView).Report
	md := reportMarkdown(v)
	if cmd.Action == "markdown" {
		return map[string]string{"markdown": md}, nil
	}
	if cmd.Action == "follow" {
		// 只准备可编辑的本地提问，不自动启动模型。控制长度，给用户保留补充问题的空间。
		access, e := m.accessFor(r)
		if e != nil || access == nil || access.Scope == "" {
			return nil, errors.New("请在原工作区重新核对报告")
		}
		return map[string]any{"scope": access.Scope, "report": result.(reportView).Link, "text": "请依据下面的学习报告摘要，指出尚需验证的结论，并建议下一次练习。\n\n下一步 · " + v.Next + "\n\n" + truncateRunes(md, 2800)}, nil
	}
	if m.DraftOwner == nil || m.Broker == nil {
		return nil, errors.New("当前工作台未提供笔记授权，请导出 Markdown")
	}
	if cmd.Action == "note" && cmd.Token == "" || cmd.Action == "prepare_note" && cmd.Token != "" {
		return nil, errors.New("请先核对内容并确认保存笔记")
	}
	token, err := m.noteGate.token(cmd.Token, m.DraftOwner(r), "report:"+v.ID+":"+result.(reportView).Link.Revision, md)
	if err != nil {
		return nil, err
	}
	if cmd.Action == "prepare_note" {
		return map[string]string{"markdown": md, "token": token}, nil
	}
	note, err := m.createNote(r.Context(), v.Title, md)
	if err != nil {
		if capabilityUnavailable(err) {
			return nil, errors.New("笔记模块已停用或不可用，请保留报告或导出 Markdown")
		}
		return nil, errors.New("未确认笔记写入结果，请先到笔记中核对，避免重复保存")
	}
	return map[string]string{"note_id": note.ID}, nil
}

// handleReports 接收 HTTP 响应与请求，无返回值。读取仅返回目录，所有显式操作严格校验参数，错误不附带用户学习内容。
func (m *Module) handleReports(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("jobs") == "1" {
		m.handleBatches(w, r)
		return
	}
	cmd := reportRequest{Action: "index"}
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "报告参数格式不正确"})
			return
		}
	}
	result, err := m.reportCommand(r, cmd)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, result)
}
