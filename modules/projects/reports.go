// 项目复盘只读取授权项目中的已保存事实。正文仅在当前响应中生成，未确认的反思和导出不进入同步或本机日志。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/iteration"
	"dashbord/modules/projects/domain/report"
	"github.com/go-chi/chi/v5"
)

// reportRequest 由用户选择时区和自然日，选择迭代时日期必须由当前项目的迭代记录提供。
type reportRequest struct {
	Kind       string `json:"kind"`
	Zone       string `json:"zone"`
	Day        string `json:"day"`
	End        string `json:"end"`
	Iteration  string `json:"iteration"`
	Plan       string `json:"plan,omitempty"`
	Base       string `json:"base,omitempty"`
	VerifyOnly bool   `json:"verify_only,omitempty"`
	// 用户保留原样采纳的摘要时才重新计算风险版本。只传核对意图，人工草稿留在浏览器。
	VerifyRisks bool `json:"verify_risks,omitempty"`
}

// reportScriptWindow 仅含 UTC 起止时间，结束时刻不计入报告。浏览器无需按设备时区重复推算自然日。
type reportScriptWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// reportPreview 是用户可手动保存到笔记或直接下载的 Markdown。没有任何发布、编辑任务或自动运行权限。
type reportPreview struct {
	// 只在 HTTP 输出时绑定请求。草稿不随普通任务更新失效，换账号、进程或还原数据后必须隔离。
	ProjectID  string         `json:"project_id"`
	DraftScope string         `json:"draft_scope"`
	Range      *reportRequest `json:"range,omitempty"`
	TreeScope  string         `json:"tree_scope"`
	Title      string         `json:"title"`
	Body       string         `json:"body"`
	Root       string         `json:"root"`
	// 仅供本次保存前核对。正文相同不能证明任务和版本来源相同，摘要不进入 Markdown 或同步载荷。
	SourceRevision string           `json:"source_revision"`
	Local          []reportSource   `json:"local,omitempty"`
	PlanLinks      []reportPlanLink `json:"plan_links,omitempty"`
	PlanRevision   string           `json:"plan_revision,omitempty"`
	// 只返回本机核对区的首屏，不能参与可携带正文或计划来源版本。
	RiskReview   *reportRiskPage `json:"risk_review,omitempty"`
	RiskRevision string          `json:"risk_revision,omitempty"`
	// 故障复盘仅提供服务器算出的日期边界，脚本摘要由控制台权限下的专用入口独立获取。
	ScriptWindow *reportScriptWindow `json:"script_window,omitempty"`
	CIRevision   string              `json:"ci_revision,omitempty"`
	// 归档页面分开核对命令和服务。两条权限独立，仅共用当前归档预览签发的本机范围。
	ArchiveRevision string `json:"archive_revision,omitempty"`
	CanPolish       bool   `json:"can_polish,omitempty"`
	// 窗口与目标只给请求内的本机来源筛选用，不能随 JSON 导出内部对象或目录。
	window         report.Window
	projectVersion time.Time
	target         string
	targetRepo     string
}

// 同一任务可同时进入多项对照。所有报告共享只读转义表，不为每一行重复分配和构建匹配器。
var reportEscapes = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;", "`", "\\`", "*", "\\*", "_", "\\_", "#", "\\#", "|", "\\|")

// reportText 接收 value（来自项目或任务的字符串），返回单行 Markdown 纯文本，无错误。
// 标题可能含链接、图片或页面指令，生成报告不能将这些内容解释为新的嵌入或活动引用。
func reportText(value string) string {
	text := strings.Join(strings.Fields(value), " ")
	return reportEscapes.Replace(text)
}

// projectReport 接收 ctx（取消上下文）、id（项目标识）和 req（期间选择），返回预览或输入、授权、查询错误。
// 同一只读事务核实所属项目、迭代和任务，使用绑定的 UTC 边界。读取后不调用外部服务，也不需要写锁。
func (s *Store) projectReport(ctx context.Context, id string, req reportRequest) (reportPreview, error) {
	var out reportPreview
	selection, err := s.prepareReportRange(ctx, id, req)
	if err != nil {
		return out, err
	}
	out.target = selection.end.SHA
	out.targetRepo = selection.end.Target
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var name, iterationTitle string
	if err = tx.QueryRowContext(ctx, "SELECT name,note_id,updated_at FROM projects_live_items WHERE id=?", id).Scan(&name, &out.Root, &out.projectVersion); err != nil {
		return out, ErrNotFound
	}
	var ending *iteration.Result
	if req.Kind == "iteration" {
		var raw sql.NullString
		if err = tx.QueryRowContext(ctx, `SELECT title,start_date,end_date,ending_json FROM projects_iterations
 WHERE id=? AND project_id=? AND recycled_at IS NULL`, req.Iteration, id).Scan(&iterationTitle, &req.Day, &req.End, &raw); err != nil {
			return out, ErrNotFound
		}
		if raw.Valid && (json.Unmarshal([]byte(raw.String), &ending) != nil || ending == nil || ending.Validate(req.Iteration) != nil) {
			return out, errors.New("迭代结转依据损坏")
		}
	} else if req.Iteration != "" {
		return out, errors.New("仅迭代报告可选择迭代")
	}
	window, err := report.Period(req.Kind, req.Day, req.End, req.Zone)
	if err != nil {
		return out, err
	}
	out.window = window
	// 与正文共用同一只读事务，版本只绑定已保存的项目和报告条件。生成报告不解析账号、不访问平台。
	if req.Kind == "release" || req.Kind == "incident" {
		var p Project
		p.ID = id
		if err = tx.QueryRowContext(ctx, "SELECT repo_remote,github_repo,git_account_id,updated_at FROM projects_live_items WHERE id=?", id).Scan(&p.RepoRemote, &p.GithubRepo, &p.GitAccountID, &p.UpdatedAt); err != nil {
			return out, err
		}
		if p.RepoRemote != "" || p.GithubRepo != "" {
			out.CIRevision = reportCIVersion(&p, req)
		}
	}
	// 已结转的任务可能在其他迭代。只纳入同项目且仍可见、确实在关闭决议中出现的稳定标识。
	previous := []string{}
	if ending != nil {
		for key := range ending.Decisions {
			previous = append(previous, key)
		}
	}
	ids, err := json.Marshal(previous)
	if err != nil {
		return out, err
	}
	// 字段列表只在服务端固定片段间选择。日报等原有报告无需加载日期约束或解析甘特图计划。
	comparePlan := req.Kind == "month" || req.Kind == "iteration"
	targets := ""
	if comparePlan {
		targets = "due_at,all_day,COALESCE(json_extract(work_json,'$.plan_span.end'),''),"
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,number,title,status,end_reason,created_at,done_at,`+targets+`
 COALESCE(json_extract(work_json,'$.blocked'),0),COALESCE(json_extract(work_json,'$.waiting'),0)
 FROM projects_live_tasks WHERE project_id=?1 AND created_at<?2
 AND (?3='' OR iteration_id=?3 OR id IN (SELECT value FROM json_each(?4)))
 ORDER BY number,id`, id, window.To.UTC(), req.Iteration, string(ids))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var tasks []report.Task
	// 复用列绑定，追加到切片时复制快照。每行先清空指针，避免下一项覆盖前一项的时间。
	var task report.Task
	fields := []any{&task.ID, &task.Number, &task.Title, &task.Status, &task.EndReason, &task.Created, &task.Done}
	if comparePlan {
		fields = append(fields, &task.Due, &task.AllDay, &task.PlanEnd)
	}
	fields = append(fields, &task.Blocked, &task.Waiting)
	for rows.Next() {
		task = report.Task{}
		if err = rows.Scan(fields...); err != nil {
			return out, err
		}
		tasks = append(tasks, task)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	summary := window.Summarize(tasks)
	first, last := window.From.Format("2006-01-02"), window.To.AddDate(0, 0, -1).Format("2006-01-02")
	out.Title = strings.Join(strings.Fields(name), " ") + " · " + window.Name + " · " + first
	var doc strings.Builder
	fmt.Fprintf(&doc, "# %s\n\n%s 至 %s（%s）\n\n期间新建 %d 项，交付 %d 项。未完成项按生成时状态列出，未统计实际耗时与个人安排。\n", reportText(out.Title), first, last, reportText(req.Zone), summary.Created, len(summary.Delivered))
	if req.Kind == "iteration" {
		fmt.Fprintf(&doc, "\n迭代 · %s。", reportText(iterationTitle))
		if ending != nil {
			doc.WriteString("已关闭，逐项去向见关闭决定。\n")
		} else {
			doc.WriteString("尚未关闭。\n")
		}
	}
	// section 接收标题和分类后的任务，向本次内存预览写入编号及单行标题，无返回值或外部错误。
	section := func(label string, list []report.Task) {
		fmt.Fprintf(&doc, "\n## %s（%d）\n", label, len(list))
		for _, task := range list {
			fmt.Fprintf(&doc, "\n- #%d %s", task.Number, reportText(task.Title))
		}
		doc.WriteString("\n")
	}
	section("期间完成", summary.Delivered)
	section("仍在跟进", summary.Open)
	section("阻塞或等待", summary.Blocked)
	// 生成与保存前复核使用相同正文，避免用户确认后遗漏改期、结转或里程碑状态变化。
	if comparePlan {
		out.writeDeliveries(&doc, tasks)
		if !req.VerifyOnly || req.VerifyRisks {
			// 保存或下载前只回传版本，原样采纳的摘要必须与正文在同一读事务中核对。
			// 预览时旧设备缺失流水仍保留规则报告。核对失败则缺少版本，客户端不能继续输出旧摘要。
			review, riskErr := readReportRisks(ctx, tx, id, window, reportRiskSelection{Kind: req.Kind, Zone: req.Zone, Iteration: req.Iteration})
			if !req.VerifyOnly {
				out.Local = readPlanActivity(ctx, tx, id, req.Iteration, window)
				out.RiskReview = review
			} else if riskErr == nil {
				out.RiskRevision = review.Revision
			}
		}
		if req.Kind == "month" || ending != nil {
			if err = out.writeClosures(ctx, tx, &doc, id, req.Iteration); err != nil {
				return out, err
			}
		}
	}
	if comparePlan || req.Kind == "archive" {
		if err = out.writeMilestones(ctx, tx, &doc, id); err != nil {
			return out, err
		}
	}
	if len(out.PlanLinks) > 0 {
		// 同名里程碑可能在两次读取间被替换。把稳定来源绑定到核对结果，避免同文异源的报告沿用旧确认。
		out.PlanRevision = timelineHash([]any{"report-plan/v1", id, req.Kind, req.Iteration, out.PlanLinks})
		if out.PlanRevision == "" {
			return out, errors.New("无法确定报告来源版本")
		}
	}
	if req.VerifyOnly {
		// 保存核对只需正文，避免在网络响应中重复发送本机跳转索引。
		out.PlanLinks = nil
	}
	switch req.Kind {
	case "release":
		if err = selection.writeReportRange(ctx, tx, &doc, id); err != nil {
			return out, err
		}
		doc.WriteString("\n## 发布核对\n\n发布计划仅表明交付意图，结果以人工核实记录为准。\n")
	case "incident":
		doc.WriteString("\n## 故障核对\n\n设备上的运行记录无法单独证明故障原因。\n")
	case "archive":
		doc.WriteString("\n## 归档核对\n\n资源和资料状态以归档时的人工核实记录为准。\n")
	}
	out.Body = doc.String()
	// 任务改名后标识不变，同名任务交换编号后正文不变。重试保存必须同时核对来源顺序和生成内容，
	// 因此在同一读事务内将两者纳入摘要。展开的本机证据和浏览器中的人工反思不参与计算。
	taskIDs := make([]string, len(tasks))
	for i := range tasks {
		taskIDs[i] = tasks[i].ID
	}
	out.SourceRevision = timelineHash([]any{"report-source/v2", id, out.projectVersion.UTC(), out.Root, req.Kind, req.Zone,
		window.From.UTC(), window.To.UTC(), req.Iteration, req.Plan, req.Base, taskIDs, out.PlanRevision, out.Title, out.Body})
	if out.SourceRevision == "" {
		return out, errors.New("无法核对报告来源")
	}
	return out, tx.Commit()
}

// reportVersion 接收 id、kind、revision（string，项目、证据类别和本机原始版本），返回只供原窗口回传的版本，无错误。
// 不把身份、恢复代次或启用周期写入报告正文。缺少本机证据仍返回空串，不能凭空生成可供采纳的版本。
func (window platformWindow) reportVersion(id, kind, revision string) string {
	if revision == "" || window.owner == "" || window.cycle == 0 {
		return ""
	}
	return projectWindowScope("report-"+kind+"/v2", id, window.owner, strconv.FormatUint(window.cycle, 10)+"/"+revision)
}

// handleProjectReport 接收 w（响应）和 r（用户选择的报告区间），无返回值。预览不缓存，失败只提示重新核对可见范围。
func (m *Module) handleProjectReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	access := m.platformWindow(r)
	owner := access.owner
	var req reportRequest
	if !decodeProjectRequest(w, r, &req) {
		return
	}
	if !access.current(m, r) {
		writeErr(w, http.StatusConflict, errors.New("请重新核对报告访问身份"))
		return
	}
	id := chi.URLParam(r, "id")
	// 限制本机 Git 读取及证据查询的总等待时间。生成和保存前重读使用同样的边界，不重试命令。
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	out, err := m.st.projectReport(ctx, id, req)
	if err != nil {
		writeErr(w, 409, errors.New("无法生成复盘，请核对时区、日期、项目和版本范围"))
		return
	}
	// 月报与迭代报告已在正文事务内读取本机计划变更。其余来源等事务结束后再读取，不能跨能力持有数据库连接。
	// 保存前跳过本机明细和外部来源。已采纳的风险摘要仅按需核对版本。
	if !req.VerifyOnly {
		if !access.current(m, r) {
			writeErr(w, http.StatusConflict, errors.New("报告访问身份已变化，请重新生成"))
			return
		}
		out.Local = m.reportSources(ctx, id, req, out)
		if req.Kind == "incident" {
			out.ScriptWindow = &reportScriptWindow{From: out.window.From.UTC(), To: out.window.To.UTC()}
		}
		// 入口显隐只反映当前可用性。每次预览和外发仍独立鉴权，模型不可用不阻断规则报告。
		out.CanPolish = m.aiOwner(r) != "" && m.st.allowsAI(ctx, id) && m.AI != nil && m.AI.Configured()
	}
	// 发布与故障核对区会在正文事务之外读取本机记录和账号状态。单次复读不能占用外部能力需要的连接。
	// 项目已回收、主树或账号已经改绑时整份丢弃，不能把新证据和旧项目正文一同展示。
	current, err := m.st.readNoteBinding(ctx, id)
	if err != nil || current.root != out.Root || !current.version.Equal(out.projectVersion) || !access.current(m, r) || ctx.Err() != nil {
		writeErr(w, 409, errors.New("报告范围已变化，请重新生成"))
		return
	}
	// 同一正文可能来自不同账号或恢复代次。只向窗口返回可复核的摘要，保存时需再向目录所有者请求授权。
	// 风险首屏、翻页和保存复核使用同一版本。CI 另设用途，防止在不同账号或恢复后复用旧运行选择。
	if out.RiskReview != nil {
		out.RiskReview.Revision = access.reportVersion(id, "risk", out.RiskReview.Revision)
	}
	out.RiskRevision = access.reportVersion(id, "risk", out.RiskRevision)
	out.CIRevision = access.reportVersion(id, "ci", out.CIRevision)
	if req.Kind == "archive" && !req.VerifyOnly {
		out.ArchiveRevision = access.reportVersion(id, "archive", out.projectVersion.UTC().Format(time.RFC3339Nano))
	}
	out.ProjectID, out.Range = id, &req
	out.DraftScope = projectWindowScope("report-draft/v1", id, owner, "")
	out.TreeScope = current.windowScope(id, owner)
	out.SourceRevision = projectWindowScope("report-source/v2", id, owner, out.SourceRevision)
	writeJSON(w, 200, out)
}
