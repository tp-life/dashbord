// 编程实验室的本机入口。身份、运行权限与一次性输入逐次核对，不提供远端地址、命令行和宿主路径参数。
package practice

import (
	"context"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
)

// labReceipt 在本机内存保存有时限的验证依据。既不保存源码，也不允许把另一设备或工作区的运行结果带入提交。
type labReceipt struct {
	Scope    string
	Evidence domain.LabEvidence
}

// labCommand 仅允许客户端提交原始作品和本机回执，日期、序号、成绩均不得由浏览器填写。
type labCommand struct {
	Work    *domain.CacheWork `json:"work,omitempty"`
	ID      string            `json:"id"`
	Project string            `json:"project"`
	Parents []string          `json:"parents"`
	Source  domain.LabSource  `json:"source"`
	Notes   string            `json:"notes"`
	Token   string            `json:"token"`
	Version string            `json:"version"`
	Build   bool              `json:"build"`
}

// labPermission 无参数，返回当前宿主对本机执行的限制原因，空串表示允许进一步核验容器环境。
func labPermission() string {
	if RunGuard != nil && RunGuard() != nil {
		return "当前主机未授权执行代码"
	}
	return ""
}

// labEnvironment 接收请求上下文与语言，返回当前可检测的镜像版本和降级原因。不启动容器、不检查外部服务。
func labEnvironment(ctx context.Context, language string) (string, string) {
	if reason := labPermission(); reason != "" {
		return "", reason
	}
	env := infrastructure.LabEnvironmentFor(ctx, language)
	return env.Version, env.Reason
}

// issueLab 接收身份范围与已核验运行摘要，返回六小时内可用的本机凭据。限量淘汰，锁内不启动运行器或访问磁盘。
func (m *Module) issueLab(scope string, e domain.LabEvidence) string {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.labProofs == nil {
		m.labProofs = map[string]labReceipt{}
	}
	for id, old := range m.labProofs {
		if e.At-old.Evidence.At >= 21600 || len(m.labProofs) >= 512 {
			delete(m.labProofs, id)
		}
	}
	token := uuid.NewString()
	m.labProofs[token] = labReceipt{scope, e}
	return token
}

// labProof 接收请求上下文、当前身份和待保存的输入，返回本次匹配的证据或失效错误。未运行可独立保存人工评阅。
func (m *Module) labProof(ctx context.Context, scope string, c labCommand) (*domain.LabEvidence, error) {
	if c.Token == "" {
		return nil, nil
	}
	m.runMu.Lock()
	proof, ok := m.labProofs[c.Token]
	m.runMu.Unlock()
	e := proof.Evidence
	now := m.now().Unix()
	if !ok || proof.Scope != scope || now < e.At || now-e.At >= 21600 || e.Digest != c.Source.Digest() {
		return nil, errors.New("输入、工作区或运行凭据已变化，请重新运行或仅保存源码")
	}
	version, reason := labEnvironment(ctx, c.Source.Language)
	if reason != "" || e.Runner != version {
		return nil, errors.New("运行器已变化，请重新核对环境或仅保存源码")
	}
	return &e, nil
}

// studyPrivateAccess 接收响应和请求，返回已核对的身份范围或空。失败已写入 HTTP 状态，接口均禁止缓存含私人代码的响应。
func (m *Module) studyPrivateAccess(w http.ResponseWriter, r *http.Request) string {
	w.Header().Set("Cache-Control", "private, no-store")
	access, err := m.accessFor(r)
	scope := r.Header.Get("X-Practice-Scope")
	if err != nil || access == nil || access.Scope == "" || (r.Method != "GET" || scope != "") && access.Scope != scope {
		writeJSON(w, 403, map[string]string{"error": "请回到原工作区重新打开学习页面"})
		return ""
	}
	return access.Scope
}

// handleLab 接收响应与查询，返回目录、环境或单个项目的版本。单条 SELECT 读取一致快照无需额外锁。默认目录不携带文件与用例。
func (m *Module) handleLab(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	if project := r.URL.Query().Get("project"); project != "" {
		if uuid.Validate(project) != nil || r.Header.Get("X-Practice-Scope") != scope {
			writeJSON(w, 403, map[string]string{"error": "请在原工作区选择实验"})
			return
		}
		rows, err := m.Store.LabRows(project, "")
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "实验版本读取失败"})
			return
		}
		heads, missing, err := domain.LabHeads(rows)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		// 完成判定只依赖已保存的本地版本、验收摘要与复盘，不接受浏览器声明的通过状态。
		accepted := []string{}
		for _, v := range rows {
			if v.CacheAccepted() {
				accepted = append(accepted, v.ID)
			}
		}
		writeJSON(w, 200, map[string]any{"heads": heads, "missing": missing, "rows": rows, "accepted": accepted})
		return
	}
	// 同一项目只展示一个最近版本的名称。打开项目时再列出全部分支，绝不根据修改时间自动覆盖其他设备的内容。
	items, err := reportRows[json.RawMessage](m.Store, `SELECT json_object('project',project,'stage',json_extract(body,'$.work.stage'),'title',json_extract(body,'$.source.title'),'language',json_extract(body,'$.source.language'),'at',stamp,'count',total)
 FROM (SELECT project,body,json_extract(body,'$.at') AS stamp,row_number() OVER(PARTITION BY project ORDER BY seq DESC,id) AS rank,count(*) OVER(PARTITION BY project) AS total FROM practice_lab)
 WHERE rank=1 ORDER BY stamp DESC,project`)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "实验目录读取失败"})
		return
	}
	writeJSON(w, 200, map[string]any{"scope": scope, "items": items, "tools": infrastructure.AvailableLabEnvironments(r.Context(), labPermission(), m.disabled.allowTool)})
}

// readLabCommand 接收响应与请求，返回已核对的工作区与输入。限制总载荷，拒绝未知字段、额外正文和非法源文件，失败写回提示。
func (m *Module) readLabCommand(w http.ResponseWriter, r *http.Request) (string, labCommand) {
	var c labCommand
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return "", c
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "请核对实验内容、字段和大小"})
		return "", c
	}
	// 两类编辑器共享路由，按实际提交的领域类型判断。已有项目不能切换类型，仓储还会核对完整版本链。
	extension := "lab"
	if c.Work != nil {
		extension = "workshop"
	}
	if m.disabled.reject(w, extension) {
		return "", c
	}
	if err := c.Source.Validate(); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return "", c
	}
	if c.Work != nil {
		if err := c.Work.Validate(c.Source); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return "", c
		}
	}
	return scope, c
}

// handleLabSave 接收响应与已授权请求，保存用户确认的不可变版本，无返回值。核验镜像在写事务前进行，避免外部操作阻塞 SQLite。
func (m *Module) handleLabSave(w http.ResponseWriter, r *http.Request) {
	scope, c := m.readLabCommand(w, r)
	if scope == "" {
		return
	}
	// 纯手录版本仍能保存，但关闭的运行器不能依靠旧回执继续签发成绩。
	if c.Token != "" && m.disabled.reject(w, "lab."+c.Source.Language) {
		return
	}
	proof, err := m.labProof(r.Context(), scope, c)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if err := m.checkCacheTarget(r.Context(), c); err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	v := domain.LabRevision{Work: c.Work, ID: c.ID, Project: c.Project, Parents: c.Parents, Source: c.Source, Notes: c.Notes, Evidence: proof}
	now := m.now().Unix()
	saved, err := localWrite(m.Store, func(unit *Store) (domain.LabRevision, error) { return application.SaveLab(unit, v, now) })
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}

// handleLabRun 接收运行请求和响应器，返回受限输出，无函数返回值。浏览器停止时上下文取消，容器独立清理，不能把停止或仅构建当成验收。
func (m *Module) handleLabRun(w http.ResponseWriter, r *http.Request) {
	scope, c := m.readLabCommand(w, r)
	if scope == "" {
		return
	}
	if m.disabled.reject(w, "lab."+c.Source.Language) {
		return
	}
	if reason := labPermission(); reason != "" {
		writeJSON(w, 403, map[string]string{"error": reason})
		return
	}
	if c.Version == "" {
		writeJSON(w, 409, map[string]string{"error": "请先核对本机运行环境"})
		return
	}
	result, err := infrastructure.RunLab(r.Context(), c.Source, c.Version, c.Build)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	result.Evidence.At = m.now().Unix()
	if !c.Build && r.Context().Err() == nil && result.Evidence.Status != "stopped" {
		result.Token = m.issueLab(scope, result.Evidence)
	}
	writeJSON(w, 200, result)
}
