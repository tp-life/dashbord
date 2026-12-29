// 部署预演只比较目标配置，既不写文件也不创建发布记录。审计沿用本机活动流水，不同步。
package deploy

import (
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"

	"dashbord/modules/deploy/caddy"
	"dashbord/modules/deploy/model"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/tp-life/workbench/events"
)

// audited 为高危操作 handler 附加固定的中文名称 action。返回 HTTP 处理器，无额外业务错误。
// 只记录资源标识和响应状态，绝不记录请求体、命令、密钥、文件名及远端输出。
func (s *Server) audited(action string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		recorder := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		handler(recorder, r)
		if s.Events == nil {
			return
		}
		severity := events.SeverityInfo
		if recorder.Status() >= 400 {
			severity = events.SeverityError
		}
		s.Events.Publish(events.Event{Type: "deploy.audit", Source: "deploy", Severity: severity, Summary: "运维 · " + action, Detail: fmt.Sprintf("对象 %s · HTTP %d", chi.URLParam(r, "id"), recorder.Status())})
	}
}

var envName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

// envChanges 比较当前文件 raw 与合并后的变量列表 desired，返回排序后的脱敏变更，无错误。
// 文件里可能有注释或多行秘密，只有合法变量名能离开后端。
func envChanges(raw string, desired []deploymodel.EnvVar) []string {
	old := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok && envName.MatchString(k) {
			old[k] = v
		}
	}
	var changes []string
	for _, kv := range desired {
		k := strings.TrimSpace(kv.Key)
		if !envName.MatchString(k) {
			continue
		}
		v := strings.ReplaceAll(strings.ReplaceAll(kv.Value, "\r", ""), "\n", `\n`)
		if prev, ok := old[k]; !ok {
			changes = append(changes, "+ "+k)
		} else if v != prev {
			changes = append(changes, "~ "+k)
		}
		delete(old, k)
	}
	for k := range old {
		changes = append(changes, "− "+k)
	}
	sort.Strings(changes)
	return changes
}

// handleConfigPreview 从请求 r 获取实例，将环境变量名变化和站点片段行范围写到 w，无返回值。
// 先按真实部署校验本机权限。任何读取错误均标明不可比较，防止误报为新增。
func (s *Server) handleConfigPreview(w http.ResponseWriter, r *http.Request) {
	dep, err := s.Store.GetDeployment(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	if !s.checkLocalHostAllowed(w, dep.HostID) {
		return
	}
	p, err := s.Store.GetProject(dep.ProjectID)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	host, err := s.Store.GetHost(dep.HostID)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	target, release, err := s.acquireDeploymentTarget(r.Context(), host)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	defer release()
	raw, err := target.ReadRemoteFile(path.Join(dep.EffectiveRemoteDir(), "shared", ".env"))
	if err != nil {
		writeErr(w, 502, fmt.Errorf("无法读取目标环境配置"))
		return
	}
	changes := envChanges(raw, deploymodel.MergeEnvVars(p.DefaultEnvVars, dep.EnvVars))
	site := "未启用，不写入"
	if dep.CaddyEnabled {
		current, err := caddy.ReadCurrent(target, dep.CaddyKey())
		if err != nil {
			writeErr(w, 502, fmt.Errorf("无法读取目标站点配置"))
			return
		}
		site = snippetChanges(current, caddy.RenderSnippet(dep))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"env": changes, "site": site})
}

// snippetChanges 计算站点片段 before 和 after 的最小连续变更区间，返回脱敏行数摘要，无异常。
// 自定义片段可能包含鉴权头，故不把原文传给浏览器。
func snippetChanges(before, after string) string {
	if before == after {
		return "无变化"
	}
	a, b := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	if a[len(a)-1] == "" {
		a = a[:len(a)-1]
	}
	if b[len(b)-1] == "" {
		b = b[:len(b)-1]
	}
	start := 1
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
		start++
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return fmt.Sprintf("第 %d 行起，替换 %d 行为 %d 行", start, len(a), len(b))
}
