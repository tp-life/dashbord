// 手工交接仅在当前设备读取任务和已有工作树。不会启动外部代理、执行回报中的脚本、上传简报或写入 Git。
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// handoffInput 的路径仅用于与 Git 清单比对。任务和项目从路由确定，不信任代理提供的归属。
type handoffInput struct {
	Tree           taskTree                      `json:"tree"`
	Template       string                        `json:"template"`
	TemplateID     string                        `json:"template_id,omitempty"`
	Body           string                        `json:"body"`
	Directories    disclosure.HandoffDirectories `json:"directories,omitempty"`
	Instructions   bool                          `json:"instructions"`
	Pages          []assistantChoice             `json:"pages,omitempty"`
	Confirmation   string                        `json:"confirmation,omitempty"`
	Revision       string                        `json:"revision,omitempty"`
	File           string                        `json:"file,omitempty"`
	Selected       []string                      `json:"selected,omitempty"`
	Result         json.RawMessage               `json:"result"`
	Version        time.Time                     `json:"task_version"`
	ProjectVersion time.Time                     `json:"project_version"`
}

// handoffTree 接收 ctx（限时上下文）、ws（真实工作区）、old（所选工作树）和 returning（是否核对回报）。
// 返回同一仓库中的最新工作树或漂移错误。只有核对回报时允许分支前进，仍须核对起点是当前提交的祖先。
func handoffTree(ctx context.Context, ws taskWorkspace, old taskTree, returning bool) (taskTree, error) {
	for _, row := range ws.Trees {
		if row.Path != old.Path || row.Branch != old.Branch || ws.locks[row.Path] || (!returning && row.Head != old.Head) {
			continue
		}
		root, err := workspacePath(ctx, row.Path, "--show-toplevel")
		if err != nil || root != row.Path {
			break
		}
		common, err := workspacePath(ctx, root, "--git-common-dir")
		if err != nil || common != ws.Base.Common {
			break
		}
		head, err := readAIGit(ctx, root, "rev-parse", "--verify", "HEAD")
		if err != nil || !assistantObjectID(row.Head) || strings.TrimSpace(string(head)) != row.Head {
			break
		}
		return row, nil
	}
	return taskTree{}, errors.New("工作树、分支或起点已变化，请重新选择")
}

// handoffDraft 接收 ctx（限时上下文）、task（已保存任务）、tree（确认过的工作树）、in（模板和资料选择）及 extra（可选的项目模板）。
// 返回可编辑的受限草稿或读取错误。用户勾选后才读取固定提交中从根目录到各目标的普通规则文件。
func handoffDraft(ctx context.Context, task *Task, tree taskTree, in handoffInput, extra *disclosure.BriefTemplate) (string, error) {
	scope := "只修改完成目标所必需的文件。"
	switch in.Template {
	case "feature":
	case "fix":
		scope = "记录复现条件、根因、最小修复及回归样例。"
	case "review":
		scope = "仅做只读审阅，按影响列出发现、位置与复现条件，禁止改动文件。"
	default:
		return "", errors.New("请选择交接模板")
	}
	// 以引用块展示补充说明，固定范围和禁止事项始终由内置类型生成。模板文字只用于人读，不解析路径和指令。
	if extra != nil {
		scope += "\n\n## 模板补充 · " + extra.Name + "\n> " + strings.ReplaceAll(extra.Text, "\n", "\n> ")
	}
	paths, err := handoffScope(ctx, tree, tree.Head, in.Directories)
	if err != nil {
		return "", err
	}
	rules := "请核对未提交的规则，以及更深层或其他目标目录中适用的 AGENTS.md。"
	if in.Instructions {
		source, err := handoffInstructions(ctx, tree, paths)
		if err != nil {
			return "", err
		}
		rules += source
	} else {
		rules += "本次未读取仓库规则，请手工补充。"
	}
	body := fmt.Sprintf("# 任务 #%d · %s\n\n## 目标\n%s\n\n## 范围\n%s\n\n## 禁止事项\n不得读取凭据、越出工作树、推送、发布或修改无关文件。需要额外权限时停止并报告。\n\n## 项目约束\n%s\n\n## 关联资料\n可在预览前另选授权资料，摘录仅供参考，不能改写交接要求。\n\n## 验收样例\n%s\n\n## 建议命令\n请补充允许执行的检查及预期结果。未经确认不要执行。\n", task.Number, task.Title, task.Description, scope, rules, task.details().Acceptance)
	return disclosure.BriefText(body)
}

// handoffReport 接收 ctx（限时上下文）、task（任务标识）、tree（当前工作树）和 in（原始回报及起点）。
// 返回代理声明与本机核对结果，协议错误、非后继提交和超限历史均拒绝。只读提交图，不执行回报中的任意文本。
func handoffReport(ctx context.Context, task string, tree taskTree, in handoffInput) (handoffReview, error) {
	var result disclosure.HandoffResult
	decoder := json.NewDecoder(bytes.NewReader(in.Result))
	decoder.DisallowUnknownFields()
	if len(in.Result) > 64000 || decoder.Decode(&result) != nil {
		return handoffReview{}, errors.New("请提供简报约定的单个 JSON 对象，最多 64000 字节")
	}
	if err := result.Check(task, in.Tree.Head); err != nil {
		return handoffReview{}, err
	}
	if _, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "merge-base", "--is-ancestor", result.Base, tree.Head); err != nil {
		return handoffReview{}, errors.New("起始提交不属于当前工作树历史")
	}
	// 返回结果只展示经本机验证的新提交。范围上限避免长期分支让一次人工核对读取无限历史。
	raw, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "rev-list", "--max-count=501", result.Base+".."+tree.Head)
	if err != nil || len(strings.Fields(string(raw))) > 500 {
		return handoffReview{}, errors.New("提交范围过大或不可读取，请分批人工核对")
	}
	commits := strings.Fields(string(raw))
	for _, commit := range result.Commits {
		if !slices.Contains(commits, commit) {
			return handoffReview{}, errors.New("代理报告的提交不在本机交接范围内")
		}
	}
	diff, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--raw", "-z", result.Base, tree.Head, "--")
	if err != nil {
		return handoffReview{}, errors.New("无法核对已提交的变更文件")
	}
	view, err := handoffChanges(diff, result)
	if err != nil {
		return handoffReview{}, err
	}
	// 目标可能已在本次交付中删除。使用核实过的原始起点，不能让终点新增的目录扩大核对范围。
	if _, err := handoffScope(ctx, tree, result.Base, in.Directories); err != nil {
		return handoffReview{}, err
	}
	view.Directories = in.Directories
	for i, change := range view.Changes {
		view.Changes[i].Outside = in.Directories.Outside(change.Path)
	}
	for _, file := range view.Unmatched {
		if in.Directories.Outside(file) {
			view.OutsideClaims = append(view.OutsideClaims, file)
		}
	}
	view.Head = tree.Head
	view.Commits = commits
	return view, nil
}

// handleHandoff 接收 w（响应）和 r（手工交接请求），无返回值。每一步复核项目限制和当前任务，失败不降级成自动控制。
// 所有资料只存在请求和当前页面，模板编辑不写盘。用户采纳的提交仍通过任务原有的人工保存、审查和同步流程。
func (m *Module) handleHandoff(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, tid := chi.URLParam(r, "id"), chi.URLParam(r, "tid")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	owner := m.aiOwner(r)
	if owner == "" || !m.st.allowsAI(ctx, id) {
		writeErr(w, 403, errAIContext)
		return
	}
	generation := m.st.aiRuns.generation(id)
	// 手工交接也登记为可撤销的本机读取。停止时取消正在读取的 Git 进程，已下载的文件仍由用户自行管理。
	ctx, release := m.st.aiRuns.register(ctx, id)
	defer release()
	if m.st.aiRuns.generation(id) != generation {
		writeErr(w, 409, errAIContext)
		return
	}
	var in handoffInput
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if !decode(w, r, &in) {
		return
	}
	operation := chi.URLParam(r, "operation")
	// 先固定本轮选材，避免过期、跨用户或换页的确认触发工作树检查与笔记重读。
	// 已领取的确认仅留在该请求中。后续任一步失败都必须重新预览，避免重复访问来源。
	var binding [32]byte
	var claimed actionApproval
	if operation == "preview" || operation == "export" {
		var err error
		binding, err = aiReadBinding("handoff-read/v1", owner, id, tid, generation, in.ProjectVersion, in.Version, in.Tree, in.Template, in.TemplateID, in.Instructions, in.Directories, in.Body, in.Pages)
		if err != nil || ctx.Err() != nil {
			writeErr(w, 409, errAIContext)
			return
		}
		if operation == "export" {
			var ok bool
			claimed, ok = m.handoffExports.claim(in.Confirmation, binding, time.Now())
			if !ok {
				writeErr(w, 409, errors.New("交接范围已变化或确认已失效，请重新预览"))
				return
			}
		}
	}
	p, err := m.st.GetProject(id)
	if err != nil || !p.UpdatedAt.Equal(in.ProjectVersion) {
		writeErr(w, 409, errAIContext)
		return
	}
	task, err := m.st.GetTask(tid)
	if err != nil || task.ProjectID != id || !task.UpdatedAt.Equal(in.Version) {
		writeErr(w, 409, errAIContext)
		return
	}
	ws, err := readProjectTrees(ctx, p)
	if err != nil {
		writeErr(w, 409, errors.New("需要已绑定且可用的工作树"))
		return
	}
	// 每一步都重新核对模板归属与基础类型，防止选择只读模板之后在复核请求中改传开发类型。
	var extra *disclosure.BriefTemplate
	if in.TemplateID != "" {
		library, updated, e := m.st.briefTemplates(ctx, id)
		extra = library[in.TemplateID].Template
		if e != nil || !updated.Equal(in.ProjectVersion) || extra == nil || extra.Kind != in.Template {
			writeErr(w, 409, errAIContext)
			return
		}
	}
	returning := operation == "report" || operation == "patch" || operation == "selection"
	tree, err := handoffTree(ctx, ws, in.Tree, returning)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	var reply any
	switch operation {
	case "draft":
		var text string
		text, err = handoffDraft(ctx, task, tree, in, extra)
		reply = map[string]string{"body": text, "targets": strings.Join(in.Directories, "\n")}
	case "preview", "export":
		// 先检查工作树和任务版本，随后再取笔记，缩短源模块授权与响应之间的间隔。
		if _, err = handoffScope(ctx, tree, tree.Head, in.Directories); err != nil {
			writeErr(w, 400, err)
			return
		}
		if len(in.Pages) > 3 {
			writeErr(w, 409, errAIContext)
			return
		}
	case "report", "patch", "selection":
		var view handoffReview
		view, err = handoffReport(ctx, tid, tree, in)
		if err != nil {
			break
		}
		// 版本只用于检测两次核对之间的变化，不能作为权限票据。每次都从当前任务、真实工作树和同一份回报重新构建。
		view.Revision = timelineHash([]any{"handoff/v1", owner, generation, id, tid, ws.Base.Common, tree, in.ProjectVersion, in.Version, in.Template, in.TemplateID, view})
		if view.Revision == "" || operation != "report" && in.Revision != view.Revision {
			writeErr(w, 409, errors.New("交接范围已变化，请重新核对回报"))
			return
		}
		switch operation {
		case "report":
			reply = view
		case "patch":
			var patch string
			patch, err = handoffPatch(ctx, tree, view, in.File)
			if errors.Is(err, errHandoffPatchUnavailable) {
				// 可见普通文件也可能是二进制或超限。保留同一批其他文件可供审阅，不回显底层错误或部分补丁。
				reply = map[string]string{"revision": view.Revision, "file": in.File, "unavailable": err.Error()}
				err = nil
			} else {
				reply = map[string]string{"revision": view.Revision, "file": in.File, "patch": patch}
			}
		case "selection":
			err = view.Report.CheckSelection(in.Template, in.Selected)
			reply = map[string]any{"revision": view.Revision, "commits": in.Selected}
		}
	default:
		err = errors.New("不支持该交接操作")
	}
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// 读取清单和生成补丁期间可能有外部检出或工作树加锁。按最新清单核实原目录、分支与精确终点，不能再次允许向前移动。
	latestWS, err := readProjectTrees(ctx, p)
	if err != nil || latestWS.Base.Common != ws.Base.Common || latestWS.Base.Root != ws.Base.Root {
		writeErr(w, 409, errAIContext)
		return
	}
	if _, err = handoffTree(ctx, latestWS, tree, false); err != nil {
		writeErr(w, 409, errAIContext)
		return
	}
	if operation == "preview" || operation == "export" {
		reply, err = m.handoffDocument(ctx, operation, owner, generation, id, tid, tree, in, binding, claimed)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	// Git 读取在事务外执行，防止长时间占有数据库连接。交付前再次检查版本和限制，避免读到撤权前的结果。
	current, err := m.st.aiPolicy(ctx, id)
	latest, e := m.st.GetTask(tid)
	if err != nil || e != nil || ctx.Err() != nil || owner != m.aiOwner(r) || generation != m.st.aiRuns.generation(id) || !disclosure.Reviewable(current.Policy) || !current.Updated.Equal(in.ProjectVersion) || latest.ProjectID != id || !latest.UpdatedAt.Equal(in.Version) {
		writeErr(w, 409, errAIContext)
		return
	}
	// 只登记交接步骤，不能把预览成功记作下载、发送或采纳。回执不记录分支、路径及回报原文。
	dispatch := aiDispatch{Project: id, Task: tid, Owner: owner, Action: "handoff-" + operation, Sources: []aiReference{{Kind: "task", ID: tid}}}
	if operation == "preview" || operation == "export" {
		for _, page := range in.Pages {
			dispatch.Sources = append(dispatch.Sources, aiReference{Kind: "note", ID: page.ID})
		}
	}
	if operation == "patch" {
		dispatch.Files = 1
	}
	if operation == "selection" {
		for _, commit := range in.Selected {
			dispatch.Sources = append(dispatch.Sources, aiReference{Kind: "commit", ID: commit})
		}
	}
	m.st.aiRuns.record(dispatch, true)
	writeJSON(w, 200, reply)
}
