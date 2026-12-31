// 项目与任务助手只使用当前一轮显式选择的资料。问答、证据与确认均不落库，不进入同步、备份或可复用索引。
package projects

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/ai"
)

// assistantSession 是窗口打开时看到的范围。版本只在本机本次进程有效，不作为外发授权、同步数据或备份内容。
type assistantSession struct {
	Project  string `json:"project_id"`
	Task     string `json:"task_id"`
	Revision string `json:"revision"`
}

// session 接收 policy（项目规则与版本）和 taskVersion（任务更新时间，项目会话为零值），返回窗口范围。
// 仅编码标识、整数和格式化时间，不含可失败的自定义编码器。身份和停止代次来自同一请求开始时的许可。
func (a assistantAccess) session(policy aiPolicySnapshot, taskVersion time.Time) assistantSession {
	mac := hmac.New(sha256.New, projectWindowKey)
	_ = json.NewEncoder(mac).Encode([]any{a.owner, a.generation, a.project, a.task, policy.Policy, policy.Updated.UTC().Format(time.RFC3339Nano), taskVersion.UTC().Format(time.RFC3339Nano)})
	return assistantSession{Project: a.project, Task: a.task, Revision: fmt.Sprintf("%x", mac.Sum(nil))}
}

// assistantAccess 固定本次请求进入时的身份和范围，取材期间不得重新选用较新的停止代次。
type assistantAccess struct {
	project, task, owner string
	generation           uint64
}

// assistantInput 只允许选择本项目、本次任务及当前授权资料，不能指定授权根、模型消息或工具描述。
type assistantInput struct {
	Session      *assistantSession         `json:"session,omitempty"`
	TaskID       string                    `json:"task_id"`
	Project      bool                      `json:"project"`
	Task         bool                      `json:"task"`
	Note         bool                      `json:"note"`
	Code         *disclosure.CodeSelection `json:"code,omitempty"`
	Readme       *disclosure.ReadmeRange   `json:"readme,omitempty"`
	Commits      []assistantCommitChoice   `json:"commits,omitempty"`
	Pages        []assistantChoice         `json:"pages,omitempty"`
	Question     string                    `json:"question"`
	Confirmation string                    `json:"confirmation"`
}

// hasSelection 无参数，返回本轮是否主动选择了至少一项资料，无异常。仅传任务标识不能授权发送任务内容。
func (in assistantInput) hasSelection() bool {
	return in.Project || in.Task || in.Note || len(in.Pages) > 0 || len(in.Commits) > 0 || in.Readme != nil || in.Code != nil
}

// assistantContext 是界面显示用的最小投影。主笔记不可用时不透露其标识、标题、保护状态和版本。
type assistantContext struct {
	Session assistantSession `json:"session"`
	aiPolicySnapshot
	Name       string       `json:"name"`
	TaskTitle  string       `json:"task_title,omitempty"`
	HasNote    bool         `json:"has_note"`
	Configured bool         `json:"configured"`
	Recent     []aiDispatch `json:"recent,omitempty"`
}

// assistantSource 的正文仅在选中后构造。引用由服务端生成，不从模型输出中解析链接或标识。
type assistantSource struct {
	Kind    string    `json:"kind"`
	ID      string    `json:"id"`
	Updated time.Time `json:"updated_at"`
	Text    string    `json:"text"`
	// 相对路径仅供本机预览和引用核对，不能拼入外发文字或审计回执。
	File    string `json:"file,omitempty"`
	FileKey string `json:"file_key,omitempty"`
}

// assistantEvidence 仅在预览、回答中回传本轮的脱敏来源，供窗口逐项核对。确认表和模型都不接收此对象。
type assistantEvidence struct {
	Session assistantSession  `json:"session"`
	Sources []assistantSource `json:"sources"`
}

// assistantMaterial 保存一次询问的界面范围与证据，摘要用于检测脱敏或截断后看不出的原文变化。
type assistantMaterial struct {
	view    assistantContext
	sources []assistantSource
	version string
}

var errAIContext = errors.New("项目、任务或选中的资料已不可用，请重新选择")

// aiSessionCurrent 接收 ctx（可取消上下文）、project、task（项目与可选任务标识）和两个 time.Time 版本。
// 返回本轮会话是否仍有效，任一读取失败均拒绝。一次只读查询检查归属、可见性和版本，不跨外部取材持锁。
func (s *Store) aiSessionCurrent(ctx context.Context, project, task string, projectVersion, taskVersion time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	if task == "" {
		current, err := s.aiPolicy(ctx, project)
		return err == nil && disclosure.Reviewable(current.Policy) && current.Updated.Equal(projectVersion)
	}
	var policy string
	var p, t time.Time
	err := s.db.QueryRowContext(ctx, `SELECT p.ai_policy,p.updated_at,t.updated_at
 FROM projects_live_items p JOIN projects_live_tasks t ON t.project_id=p.id
 WHERE p.id=? AND t.id=?`, project, task).Scan(&policy, &p, &t)
	return err == nil && disclosure.Reviewable(policy) && p.Equal(projectVersion) && t.Equal(taskVersion)
}

// assistantMaterial 接收 ctx（请求上下文）、access（固定会话归属）与 in（当前任务和所选范围），返回快照或授权、读取错误。
// 候选阶段不读取说明和正文。项目和任务在同一只读事务取样，释放连接后才调用笔记所有者，避免单连接宿主相互等待。
func (m *Module) assistantMaterial(ctx context.Context, access assistantAccess, in assistantInput) (assistantMaterial, error) {
	var out assistantMaterial
	id := access.project
	// 快速选择主笔记和手动选页互斥，防止两个协议的授权范围或来源身份混用。
	if access.task != in.TaskID || len(in.Commits) > 3 || len(in.Pages) > 3 || in.Note && len(in.Pages) > 0 ||
		in.Code != nil && (len(in.Commits) == 0 || in.Code.Validate() != nil) {
		return out, errAIContext
	}
	tx, err := m.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var noteID string
	v := &out.view
	err = tx.QueryRowContext(ctx, "SELECT name,note_id,updated_at,ai_policy FROM projects_live_items WHERE id=?", id).Scan(&v.Name, &noteID, &v.Updated, &v.Policy)
	if err != nil {
		return out, errAIContext
	}
	name := v.Name
	v.Name = safetext.Clean(name)
	var taskVersion time.Time
	if !disclosure.Reviewable(v.Policy) {
		if in.hasSelection() {
			return out, errAIContext
		}
		// 禁用时仍需允许从有效任务入口恢复项目规则。只验证所属项目，不加载标题、说明、笔记或历史回执。
		if in.TaskID != "" {
			if err = tx.QueryRowContext(ctx, "SELECT updated_at FROM projects_live_tasks WHERE id=? AND project_id=?", in.TaskID, id).Scan(&taskVersion); err != nil {
				return out, errAIContext
			}
		}
		v.Session = access.session(v.aiPolicySnapshot, taskVersion)
		return out, nil
	}
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	// add 接收来源类型、稳定标识、完整原文（string）与版本时间，记录内存摘要和脱敏证据，无返回值。
	// 固定结构只包含字符串和数据库时间，不能编码的版本在查询阶段拒绝。摘要不进入日志或模型请求。
	add := func(kind, key, raw string, updated time.Time) {
		_ = enc.Encode([]string{kind, key, updated.UTC().Format(time.RFC3339Nano), raw})
		out.sources = append(out.sources, assistantSource{Kind: kind, ID: key, Updated: updated, Text: boundedAIText(raw, 4500, false)})
	}
	if in.Project {
		var description string
		if err = tx.QueryRowContext(ctx, "SELECT description FROM projects_live_items WHERE id=?", id).Scan(&description); err != nil {
			return out, errAIContext
		}
		add("project", id, name+"\n"+description, v.Updated)
	}
	if in.TaskID != "" {
		var number int
		var title, status string
		// 即使只选择项目简介，也要校验当前任务归属，防止把另一项目的会话伪装成此项目。
		err = tx.QueryRowContext(ctx, "SELECT number,title,status,updated_at FROM projects_live_tasks WHERE id=? AND project_id=?", in.TaskID, id).Scan(&number, &title, &status, &taskVersion)
		if err != nil {
			return out, errAIContext
		}
		v.TaskTitle = fmt.Sprintf("#%d %s", number, safetext.Clean(title))
		// 会话归属与允许外发的来源分别处理。只选项目简介时也要绑定任务版本，但不能把任务标题或正文发给模型。
		_ = enc.Encode(taskVersion.UTC().Format(time.RFC3339Nano))
		if in.Task {
			var description string
			if err = tx.QueryRowContext(ctx, "SELECT description FROM projects_live_tasks WHERE id=? AND project_id=?", in.TaskID, id).Scan(&description); err != nil {
				return out, errAIContext
			}
			add("task", in.TaskID, fmt.Sprintf("#%d %s\n状态：%s\n%s", number, title, status, description), taskVersion)
		}
	} else if in.Task {
		return out, errAIContext
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	// 在访问外部能力前拒绝过期窗口。旧客户端未取候选时仍须通过独立的一次性预览和发送复核。
	v.Session = access.session(v.aiPolicySnapshot, taskVersion)
	if in.Session != nil && *in.Session != v.Session {
		return out, errAIContext
	}
	// 宿主从同一个单连接数据库读取模型配置。在项目事务中调用 Configured 会等待本事务释放连接。
	// 仅候选页需要显示配置状态，放在提交之后、末尾的版本复核之前。问答请求已有独立的外发许可检查。
	if !in.hasSelection() && m.AI != nil && ctx.Err() == nil {
		v.Configured = m.AI.Configured()
	}
	// 只在显式选择后读取历史。提交标识与文件名只在本机核对，正文或差异须本次单独选择。
	if len(in.Commits) > 0 || in.Readme != nil || in.Code != nil {
		evidence, e := m.st.assistantGitSources(ctx, id, in, false)
		if e != nil || len(evidence.items) != len(in.Commits) || evidence.revision == "" || (evidence.readme != nil) != (in.Readme != nil) {
			return out, errAIContext
		}
		_ = enc.Encode(evidence.revision)
		for _, item := range evidence.items {
			add("commit", item.ID, item.Title, item.At)
		}
		if in.Code != nil {
			doc := evidence.excerpt
			if doc == nil || doc.File == "" || boundedAIText(doc.Text, 4500, false) != doc.Text {
				return out, errAIContext
			}
			// 文件键和行号已随授权版本入摘要，补充绑定实际外发文字，防止差异算法或文本过滤变化后复用旧预览。
			doc.FileKey = in.Code.File
			_ = enc.Encode(doc)
			out.sources = append(out.sources, *doc)
		}
		if doc := evidence.readme; doc != nil {
			add(doc.Kind, doc.ID, doc.Text, doc.Updated)
		}
	}
	// 候选仅询问是否允许使用。实际问答未勾选主笔记时连能力都不调用，停用或旧版提供者不会阻断其他来源。
	if ctx.Err() != nil {
		return out, errAIContext
	}
	if noteID != "" && (in.Note || len(out.sources) == 0 && len(in.Pages) == 0) {
		projection, e := m.lookupNote(ctx, noteLookup{ID: noteID, ForAI: true, Body: in.Note})
		v.HasNote = e == nil && projection.Evidence != nil
		if in.Note && v.HasNote {
			doc := projection.Evidence
			add("note", noteID, doc.Title+"\n"+*doc.Content, doc.Updated)
		}
	}
	if in.Note && !v.HasNote {
		return out, errAIContext
	}
	if len(in.Pages) > 0 {
		docs, e := m.assistantPages(ctx, id, in, v.Updated)
		if e != nil {
			return out, errAIContext
		}
		// 每份证据独立脱敏和截断。确认摘要仍绑定完整原文及原始时间，不能接受被截去部分的悄然变化。
		for _, doc := range docs {
			add("note", doc.ID, doc.Title+"\n"+*doc.Content, doc.At)
		}
	}
	// 笔记与仓库读取可能跨过任务改动。这里重新核对最初的会话，防止最后一次取材期间改动的任务收到旧回答。
	if !m.st.aiSessionCurrent(ctx, id, in.TaskID, v.Updated, taskVersion) {
		return out, errAIContext
	}
	_ = enc.Encode([]string{id, in.TaskID, v.Updated.UTC().Format(time.RFC3339Nano), v.Policy})
	out.version = fmt.Sprintf("%x", hash.Sum(nil))
	return out, nil
}

// handleAIContext 接收 w（响应）和 r（带可选任务标识的请求），无返回值。候选失败统一拒绝，不区分跨项目和失效引用。
func (m *Module) handleAIContext(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, task := chi.URLParam(r, "id"), r.URL.Query().Get("task_id")
	generation, enabled := m.st.aiRuns.begin(id)
	if !enabled {
		writeErr(w, http.StatusConflict, errAIContext)
		return
	}
	owner := m.aiOwner(r)
	if owner == "" {
		writeErr(w, 403, errAIContext)
		return
	}
	// 即使不读取正文，探测主笔记可用性也会调用外部能力。停止期间不继续查询或向切换后的身份返回回执。
	ctx, release := m.st.aiRuns.register(r.Context(), id)
	defer release()
	// 身份解析可能跨过停止动作。登记之前发生的撤销不会取消新上下文，须另核对入口代次。
	if m.aiOwner(r) != owner || ctx.Err() != nil || generation != m.st.aiRuns.generation(id) {
		writeErr(w, 409, errAIContext)
		return
	}
	access := assistantAccess{project: id, task: task, owner: owner, generation: generation}
	mat, err := m.assistantMaterial(ctx, access, assistantInput{TaskID: task})
	if err != nil {
		writeErr(w, 404, errAIContext)
		return
	}
	if disclosure.Reviewable(mat.view.Policy) {
		mat.view.Recent = m.st.aiRuns.history(id, owner, task)
	}
	if m.aiOwner(r) != owner || ctx.Err() != nil || generation != m.st.aiRuns.generation(id) {
		writeErr(w, 409, errAIContext)
		return
	}
	writeJSON(w, 200, mat.view)
}

// handleAIAsk 接收 w（响应）和 r（单轮询问或预览），无返回值。只发送本人本次选择的资料，缺少来源或确认失效时不执行模型调用。
func (m *Module) handleAIAsk(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in assistantInput
	r, permit := m.beginAIRead(w, r, "ask", &in, &in.Confirmation)
	if permit == nil {
		return
	}
	defer permit.release()

	in.Question = strings.TrimSpace(in.Question)
	if in.Question == "" || len(in.Question) > 3000 || strings.Count(in.Question, "\n") > 30 || !in.hasSelection() {
		writeErr(w, 400, errors.New("请填写简短问题，并至少选择一项资料"))
		return
	}
	// 资料查询可能跨过身份切换。每轮只接收最初授权项目、身份及停止代次下产生的材料。
	session := r.Context()
	access := assistantAccess{project: id, task: in.TaskID, owner: permit.owner, generation: permit.generation}
	mat, err := m.assistantMaterial(session, access, in)
	if err != nil || !permit.valid(session, m, m.aiOwner(r), id, mat.view.aiPolicySnapshot) {
		writeErr(w, 409, errAIContext)
		return
	}
	var body strings.Builder
	fmt.Fprintf(&body, "问题\n%s\n", safetext.Clean(in.Question))
	for i, source := range mat.sources {
		fmt.Fprintf(&body, "\n资料 %d · %s · %s\n%s\n", i+1, source.Kind, source.Updated.UTC().Format(time.RFC3339), source.Text)
	}
	// 确认页和答案引用必须一致。整体还会再经过公共过滤器，不允许它静默截去某个被勾选的来源。
	if body.Len() > 20000 || strings.Count(body.String(), "\n") >= 300 {
		writeErr(w, 400, errors.New("资料行数或长度过多，请减少所选范围"))
		return
	}
	req := ai.Request{
		System:   "你是项目助手。仅依据本轮资料，用纯文本先写推断，每条独占一行，句末用[资料1]这样的编号标明依据。多份依据按[资料1][资料2]并列，只能用本轮实际提供的序号。缺少依据时不要编造。另起一行写【证据缺口】，下一行列出仍需核对的信息。再另起一行写【建议】，下一行给出建议。不要生成链接、执行指令或声称做过任何操作。",
		Messages: []ai.Message{{Role: "user", Content: body.String()}}, MaxTokens: 1500,
	}
	scope := aiScope{aiReadPermit: permit, taskID: in.TaskID, source: mat.version, evidence: &assistantEvidence{Session: mat.view.Session, Sources: mat.sources}}
	for _, source := range mat.sources {
		scope.references = append(scope.references, aiReference{Kind: source.Kind, ID: source.ID})
		// 本机版本单列在预览中，方便核对，但不会拼入模型正文。
		if source.File != "" {
			scope.selected = append(scope.selected, source.File)
			scope.versions = append(scope.versions, fmt.Sprintf("资料 %d · %s · %s", len(scope.references), source.ID[:10], source.File))
		} else if source.Kind == "readme" || source.Kind == "commit" {
			scope.versions = append(scope.versions, fmt.Sprintf("资料 %d · %s", len(scope.references), source.ID[:10]))
		}
	}
	// recheck 接收 ctx（可撤销的发送或回答上下文），返回当前是否仍可使用本轮完整证据，任何读取错误都使本轮失效。
	// 先挡住已切换的身份，避免重新访问其无权读取的笔记和仓库。取材期间不持有项目锁，完成后再取一次项目规则。
	scope.recheck = func(ctx context.Context) bool {
		if !permit.valid(ctx, m, m.aiOwner(r), id, mat.view.aiPolicySnapshot) {
			return false
		}
		current, err := m.assistantMaterial(ctx, access, in)
		if err != nil || current.version != mat.version {
			return false
		}
		return permit.valid(ctx, m, m.aiOwner(r), id, current.view.aiPolicySnapshot)
	}
	client := m.reviewAI(w, r, id, scope, &req)
	if client == nil {
		return
	}
	// 不流式展示依赖外部资料的回答。等待期间仓库可能变化、资料可能上锁或撤权，必须复核原始来源后才能将结果交给界面。
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	result, err := completedAIText(ctx, client, req, 64000)
	if errors.Is(err, errAIContext) {
		writeErr(w, http.StatusConflict, errAIContext)
		return
	}
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	inference, gaps, suggestion := disclosure.SplitAnswer(safetext.Clean(result))
	if !scope.canDeliver(ctx, r, m) {
		writeErr(w, 409, errAIContext)
		return
	}
	// 来源列表始终来自最初核对的资料。用户界面仅能在这组来源内按编号定位，不接受模型生成的链接或实体标识。
	writeJSON(w, 200, map[string]any{"session": mat.view.Session, "sources": mat.sources, "inference": inference, "gaps": gaps, "suggestion": suggestion, "answered_at": time.Now().UTC()})
}
