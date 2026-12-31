// 项目检索与时间线按来源即时读取，不维护第二份索引。设备上的工作流和提交扫描缓存只出现在本机视图。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
)

const capKnowledgeQuery = "notes.knowledge_query.v2"

// activityRequest 每次只读一个来源。空查询按真实更新时间展示，不通过猜测项目更新时间替代无时间戳的事实。
type activityRequest struct {
	// 仅由服务器设置，不能由浏览器指定，也不随检索条件发送给笔记提供者。
	viewer string
	From   *time.Time `json:"from,omitempty"`
	To     *time.Time `json:"to,omitempty"`

	Scope  string `json:"scope"`
	Source string `json:"source"`
	Query  string `json:"query"`
	Cursor string `json:"cursor,omitempty"`
	// 仅统一时间线需要各行游标。普通检索、任务选择和助手取材仍只给整页的下一位置。
	Merged bool `json:"merged,omitempty"`
}

// activityItem 仅携带可见的导航投影。禁止返回工作流检查点、进程号、平台账号、任务描述或资料正文。
type activityItem struct {
	ID        string     `json:"id"`
	Project   string     `json:"project,omitempty"`
	Name      string     `json:"name,omitempty"`
	Title     string     `json:"title"`
	Task      string     `json:"task,omitempty"`
	Milestone string     `json:"milestone,omitempty"`
	At        *time.Time `json:"at,omitempty"`
}

// activityFilter 接收 tx（只读事务）、id（起点项目）与 scope（范围），返回固定 SQL 条件、绑定值或范围失效错误。
// 项目组必须仍然有效，不能在权限变化或归属失效后自动扩大到全部项目。项目与成员均从当前工作台可见视图读取。
func activityFilter(tx *sql.Tx, id, scope string) (string, string, error) {
	var group string
	if err := tx.QueryRow("SELECT group_id FROM projects_live_items WHERE id=?", id).Scan(&group); err != nil {
		return "", "", ErrNotFound
	}
	switch scope {
	case "project":
		return "p.id=?1", id, nil
	case "all":
		return "?1='all'", "all", nil
	case "group":
		g, err := scanProjectGroup(tx.QueryRow(groupSelect+" WHERE id=?", group))
		if err == nil && group != "" && g.Active() {
			return "p.group_id=?1", group, nil
		}
	}
	return "", "", errors.New("检索范围已失效")
}

// activitySQL 接收 source（来源标识），返回固定列顺序的查询片段，未知来源返回空串，无异常。
// 搜索只读取本项目模块拥有的事实。议题和评审采用用户已保存的关联，时间代表任务变更，不能推断平台最近操作。
// 时间线按页面、任务、运行或项目内提交标识去重，不按通知次数累计。版本计划没有创建时间，仅参与搜索。
func activitySQL(source string) string {
	switch source {
	case "task":
		return `SELECT t.id,p.id,p.name,t.title,t.id,t.updated_at AS stamp
 FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
 WHERE (?2='' OR instr(lower(t.title),?2) OR instr(lower(t.description),?2) OR '#'||t.number=?2)`
	case "requirement":
		return `SELECT r.id,p.id,p.name,r.title,'',r.updated_at AS stamp
 FROM projects_requirements r JOIN projects_live_items p ON p.id=r.project_id
 WHERE r.recycled_at IS NULL AND (?2='' OR instr(lower(r.title||char(10)||r.background||char(10)||r.proposal||char(10)||r.criteria||char(10)||r.conclusion),?2))`
	case "commit":
		// 一个提交可被多个任务扫描到，缓存的摘要或时间也可能不一致。固定选同项目最小可见任务标识，
		// 避免 DISTINCT 把同一提交的两份投影分别留在不同页；不同项目仍各自保留一条。
		return `SELECT c.sha,p.id,p.name,c.subject,'',c.at AS stamp
 FROM projects_task_commits c JOIN projects_live_tasks t ON t.id=c.task_id JOIN projects_live_items p ON p.id=t.project_id
 WHERE (?2='' OR instr(lower(c.subject),?2) OR instr(c.sha,?2))
 AND NOT EXISTS (SELECT 1 FROM projects_task_commits prior JOIN projects_live_tasks owner ON owner.id=prior.task_id
 WHERE prior.sha=c.sha AND prior.task_id<c.task_id AND owner.project_id=p.id)`
	case "issue":
		// 单独输入 #数字 表示平台议题编号。即便另一张任务的标题含有该短号，也不能把 #123 当作 #12。
		return `SELECT t.id,p.id,p.name,'#'||json_extract(t.work_json,'$.issue.number')||' · '||t.title,t.id,t.updated_at AS stamp
 FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
 WHERE json_extract(t.work_json,'$.issue.number')>0 AND
 CASE WHEN ?2 GLOB '#[0-9]*' AND substr(?2,2) NOT GLOB '*[^0-9]*'
 THEN '#'||json_extract(t.work_json,'$.issue.number')=?2
 ELSE (?2='' OR instr(lower(t.title),?2) OR instr('#'||json_extract(t.work_json,'$.issue.number'),?2)) END`
	case "review", "development":
		return developmentActivitySQL(source)
	case "run":
		return `SELECT w.id,p.id,p.name,json_extract(w.payload,'$.name')||' · '||w.state,'',w.updated_at AS stamp
 FROM projects_workflow_runs w JOIN projects_live_items p ON p.id=w.project_id
 WHERE json_extract(w.payload,'$.owner')=p.id AND json_extract(w.payload,'$.id')=w.id
 AND (?2='' OR instr(lower(json_extract(w.payload,'$.name')),?2) OR w.state=?2)`
	case "release":
		return `SELECT r.id,p.id,p.name,json_extract(r.payload,'$.version'),'',NULL AS stamp
 FROM projects_release_plans r JOIN projects_live_items p ON p.id=r.project_id
 WHERE json_extract(r.payload,'$.project_id')=p.id AND ?2<>'' AND
 (instr(lower(json_extract(r.payload,'$.version')),?2) OR instr(lower(json_extract(r.payload,'$.notes')),?2) OR instr(json_extract(r.payload,'$.sha'),?2))`
	}
	return ""
}

// localActivity 接收 ctx（限时上下文）、id（起点项目）与 req（单来源请求），返回最多 21 个导航项或来源错误。
// 成员范围与查询使用同一只读事务，不加写锁。排序补充项目和事件标识以稳定同一时刻的分页。
func (s *Store) localActivity(ctx context.Context, id string, req activityRequest) ([]activityItem, error) {
	if req.Source == "receipt" {
		return s.receiptActivity(ctx, id, req)
	}
	fragment := activitySQL(req.Source)
	if fragment == "" && req.Source != "plan" {
		return nil, errors.New("未知检索来源")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	filter, arg, err := activityFilter(tx, id, req.Scope)
	if err != nil {
		return nil, err
	}
	// 过滤先于分页。使用来源自己的时间列，避免将发布计划的空时间误认为今天。
	pos, err := req.position(id)
	if err != nil {
		return nil, err
	}
	// 设备历史按事件表的索引分成同刻和更早两段，不能把项目展示列作为事件排序键。
	// 与其他来源共用当前事务中的授权范围，绝不跨页复用项目名称和可见性。
	if req.Source == "plan" {
		out, err := readPlanPage(ctx, tx, req, arg, pos)
		if err != nil {
			return nil, err
		}
		return out, tx.Commit()
	}
	// 投影列显式命名，不能用两个同名的 id 推进游标。时间相同时继续按项目、事件标识严格向后读取。
	// 日期和游标条件只在需要时加入，避免空值分支使 SQLite 无法按时间范围选择索引。
	// 当前任务投影与本机操作可能来自同一次提交。统一时间线只保留更具体的事件；
	// 单独查询任务仍保留所有任务，历史记录也不改变任务选择器和助手的行为。
	if req.Merged && req.Source == "task" && req.Query == "" {
		fragment += " AND NOT EXISTS (SELECT 1 FROM projects_plan_activity e WHERE e.task_id=t.id AND e.at=t.updated_at AND e.project_id=t.project_id)"
	}
	query := "WITH facts(event_id,owner_id,owner_name,label,task_id,stamp) AS (" + fragment + " AND " + filter + ") SELECT * FROM facts WHERE 1=1"
	args := []any{arg, strings.ToLower(req.Query)}
	if req.From != nil {
		query += " AND stamp>=?"
		args = append(args, *req.From)
	}
	if req.To != nil {
		query += " AND stamp<?"
		args = append(args, *req.To)
	}
	if pos.At != nil {
		query += " AND stamp<=? AND (stamp<? OR (owner_id,event_id)>(?,?))"
		args = append(args, *pos.At, *pos.At, pos.Project, pos.ID)
	} else if pos.ID != "" {
		query += " AND (owner_id,event_id)>(?,?)"
		args = append(args, pos.Project, pos.ID)
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY stamp DESC,owner_id,event_id LIMIT 21", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []activityItem{}
	for rows.Next() {
		var hit activityItem
		if err = rows.Scan(&hit.ID, &hit.Project, &hit.Name, &hit.Title, &hit.Task, &hit.At); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// activityNotes 只携带已知笔记标识，不向笔记发送项目标题、描述或范围内的任务。
type activityNotes struct {
	// 仅在请求内按项目顺序比较绑定。未导出的字段不会把项目标识、版本和移除历史发送给笔记。
	bindings []activityBinding
	From     *time.Time `json:"from,omitempty"`
	To       *time.Time `json:"to,omitempty"`

	Roots   []string   `json:"roots"`
	Pages   []string   `json:"pages"`
	Query   string     `json:"query"`
	AfterAt *time.Time `json:"after_at,omitempty"`
	AfterID string     `json:"after_id,omitempty"`
}

// activityBinding 保留每个贡献项目的关联状态。去重后的笔记集合相同，不能证明共享关系和项目组成员没有变化。
type activityBinding struct {
	project, root, links string
	version              time.Time
}

// noteScope 接收 ctx（限时上下文）、id（起点）和 req（请求），返回去重后有序的目标集合或查询错误。
// 读取完成即释放项目事务，调用笔记能力期间不能占用连接。直接引用不能扩大为整棵目录。
func (s *Store) noteScope(ctx context.Context, id string, req activityRequest) (activityNotes, error) {
	pos, err := req.position(id)
	if err != nil {
		return activityNotes{}, err
	}
	out := activityNotes{Query: req.Query, AfterAt: pos.At, AfterID: pos.ID, From: req.From, To: req.To}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	filter, arg, err := activityFilter(tx, id, req.Scope)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT p.id,p.note_id,p.knowledge_json,p.updated_at FROM projects_live_items p WHERE "+filter+" ORDER BY p.id", arg)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var binding activityBinding
		if err = rows.Scan(&binding.project, &binding.root, &binding.links, &binding.version); err != nil {
			return out, err
		}
		links, err := decodeKnowledge(binding.links)
		if err != nil {
			return out, err
		}
		if binding.root != "" {
			out.Roots = append(out.Roots, binding.root)
		}
		// 无任何可见资料的项目不贡献检索结果，其无关编辑不应令整个工作台的搜索失效。
		pages := activeKnowledge(links)
		if binding.root != "" || len(pages) > 0 {
			binding.version = binding.version.UTC()
			out.bindings = append(out.bindings, binding)
		}
		out.Pages = append(out.Pages, pages...)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	sort.Strings(out.Roots)
	sort.Strings(out.Pages)
	out.Roots = slices.Compact(out.Roots)
	// 同一标识可以同时是甲项目的主树和乙项目的共享单页。主树已包含该页，只对本次授权范围去重。
	// 保留两边的原始绑定便于返回前核对；撤掉主树后仍能单独检索乙项目明确关联的这一页。
	out.Pages = slices.DeleteFunc(slices.Compact(out.Pages), func(page string) bool {
		_, linked := slices.BinarySearch(out.Roots, page)
		return linked
	})
	return out, tx.Commit()
}

// noteActivity 接收 ctx（限时上下文）、id（项目）及 req（检索请求），返回已授权的单页导航项或失效错误。
// 只接受笔记协议明示的三个字段。跨模块调用完成后重读项目授权范围，防止请求在途时已解除的资料继续显示。
func (m *Module) noteActivity(ctx context.Context, id string, req activityRequest) ([]activityItem, error) {
	scope, err := m.st.noteScope(ctx, id, req)
	if err != nil {
		return nil, err
	}
	if len(scope.Roots)+len(scope.Pages) == 0 {
		return []activityItem{}, nil
	}
	if m.Broker == nil {
		return nil, errDraftNoteUnavailable
	}
	raw, err := json.Marshal(scope)
	if err != nil {
		return nil, err
	}
	res, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), capKnowledgeQuery, json.RawMessage(raw))
	data, ok := res.([]byte)
	var entries []struct {
		ID    string    `json:"id"`
		Title string    `json:"title"`
		At    time.Time `json:"at"`
	}
	if err != nil || ctx.Err() != nil || !ok || !decodeProjectMessage(data, &entries) || entries == nil || len(entries) > activityPageSize+1 {
		return nil, errDraftNoteUnavailable
	}
	// 没有主树时只有明确共享的单页可见。主树后代归属由笔记能力核实，项目不持有目录副本。
	// 整页（含用于探测下页的末项）必须严格位于游标之后，避免重复记录和越界时间泄露下一页的存在。
	previous := activityItem{ID: scope.AfterID, At: scope.AfterAt}
	seen := make(map[string]bool, len(entries))
	out := make([]activityItem, 0, len(entries))
	for _, item := range entries {
		hit := activityItem{ID: item.ID, Title: item.Title, At: &item.At}
		if item.ID == "" || len(item.ID) > 1024 || strings.ContainsRune(item.ID, 0) || item.At.IsZero() || seen[item.ID] ||
			len(scope.Roots) == 0 && !slices.Contains(scope.Pages, item.ID) ||
			scope.From != nil && item.At.Before(*scope.From) || scope.To != nil && !item.At.Before(*scope.To) ||
			previous.At != nil && compareTimedActivity(previous, hit) >= 0 {
			return nil, errDraftNoteUnavailable
		}
		seen[item.ID] = true
		out = append(out, hit)
		previous = hit
	}
	current, err := m.st.noteScope(ctx, id, req)
	if err != nil || !slices.Equal(current.bindings, scope.bindings) {
		return nil, errDraftNoteUnavailable
	}
	return out, nil
}

// handleProjectActivity 接收 w（响应）及 r（单来源 POST 请求），无返回值。查询词不进入地址、访问日志或浏览器历史。
// 各来源分别限制耗时，任一失败都不推断命中总数，也不使用旧缓存回填。
func (m *Module) handleProjectActivity(w http.ResponseWriter, r *http.Request) {
	m.serveActivity(w, r, false)
}

// serveActivity 接收 w（响应）、r（来源请求）和 scripts（是否经专用脚本权限路由），无返回值。
// 权限范围由注册的处理函数固定，普通入口即使伪造来源也不能借检索或计数读取受限运行。
func (m *Module) serveActivity(w http.ResponseWriter, r *http.Request, scripts bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner := m.windowReader(r)
	// 每一页使用独立请求号，只用于核对本次回执。它不能进入查询指纹，否则翻页时无法复用上一页游标。
	var input struct {
		activityRequest
		RequestID string `json:"request_id"`
	}
	if !decodeProjectRequest(w, r, &input) {
		return
	}
	if input.RequestID != "" {
		token, err := uuid.Parse(input.RequestID)
		if err != nil || token == uuid.Nil || token.String() != input.RequestID {
			writeErr(w, 400, errors.New("检索请求标识无效"))
			return
		}
	}
	req := input.activityRequest
	// 终端按当地自然日计算左右边界，数据库以 UTC 绑定，避免按字符串比较不同时区偏移。
	if req.From != nil {
		start := req.From.UTC()
		req.From = &start
	}
	if req.To != nil {
		end := req.To.UTC()
		req.To = &end
	}
	if req.From != nil && req.To != nil && !req.From.Before(*req.To) {
		writeErr(w, 400, errors.New("请核对时间范围"))
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if len(req.Query) > 512 || strings.ContainsRune(req.Query, 0) {
		writeErr(w, 400, errors.New("检索词或分页无效"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	id := chi.URLParam(r, "id")
	if owner == "" || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("访问范围已变化，请重新检索"))
		return
	}
	req.viewer = owner
	var hits []activityItem
	var err error
	if scripts != (req.Source == "script") {
		writeErr(w, http.StatusForbidden, errors.New("当前入口不支持该检索来源"))
		return
	}
	if scripts {
		hits, err = m.scriptActivity(ctx, id, req)
	} else if req.Source == "note" {
		hits, err = m.noteActivity(ctx, id, req)
	} else {
		hits, err = m.st.localActivity(ctx, id, req)
	}
	if err != nil || ctx.Err() != nil || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("当前来源暂不可用，请核对范围与权限"))
		return
	}
	page, err := req.page(id, hits)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	// 空页同样要证明查询归属，不能把缺失的数据误报成零条。旧客户端没有请求号，沿用原响应格式。
	if page.Items == nil {
		page.Items = []activityItem{}
	}
	if input.RequestID == "" {
		writeJSON(w, 200, page)
		return
	}
	writeJSON(w, 200, struct {
		activityPage
		RequestID string `json:"request_id"`
		Project   string `json:"project_id"`
		Source    string `json:"source"`
		Scope     string `json:"scope"`
	}{page, input.RequestID, id, req.Source, req.Scope})
}
