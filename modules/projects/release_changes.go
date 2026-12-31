// 版本草稿的范围预览只读取当前项目。提交列表和任务候选为本机派生内容，只有用户采纳的说明随原有版本计划同步。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"dashbord/modules/projects/domain/release"
)

// releaseTaskHint 只供用户挑选。标题不会自动写入可能对外公开的说明，编号不用于修改任务。
type releaseTaskHint struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// releaseChanges 描述不含起点、含终点的历史。空起点指本机完整可达历史，提交数量包括不重复列入说明的合并提交。
type releaseChanges struct {
	From  string            `json:"from"`
	To    string            `json:"to"`
	Count int               `json:"count"`
	Level string            `json:"level"`
	Notes string            `json:"notes"`
	Tasks []releaseTaskHint `json:"tasks"`
}

// releaseCommits 接收 ctx（限时请求）、dir（仓库）、from（可空起点）与 to（目标完整提交），返回提交列表或范围错误。
// 禁止分支、短号、替代对象和分叉范围。浅仓库缺失的历史及超限结果不可伪装为完整说明。
func releaseCommits(ctx context.Context, dir, from, to string) ([]Commit, error) {
	if to == "" {
		return nil, errors.New("请选择发布提交")
	}
	for _, sha := range []string{to, from} {
		if sha == "" {
			continue
		}
		if (len(sha) != 40 && len(sha) != 64) || validSHA(sha) != nil {
			return nil, errors.New("请使用完整提交标识")
		}
		raw, err := runGit(ctx, dir, "--no-replace-objects", "rev-parse", "--verify", sha+"^{commit}")
		if err != nil || strings.TrimSpace(string(raw)) != sha {
			return nil, errors.New("范围中的提交在本机不可用")
		}
	}
	shallow, err := runGit(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil || strings.TrimSpace(string(shallow)) != "false" {
		return nil, errors.New("请补全本机历史后重新生成说明")
	}
	args := []string{"--no-replace-objects", "log", "--format=" + logFormat, "--date-order", "-n", strconv.Itoa(maxLog + 1), to}
	if from != "" {
		if _, err := runGit(ctx, dir, "--no-replace-objects", "merge-base", "--is-ancestor", from, to); err != nil {
			return nil, errors.New("起点必须是目标提交的祖先")
		}
		args = append(args, "^"+from)
	}
	out, err := runGit(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, errors.New("无法读取指定范围内的历史")
	}
	entries := parseLog(out)
	// 提交正文可能包含旧格式的记录分隔符。发生歧义时拒绝生成残缺说明，不能把正文伪解析成另一条提交。
	if strings.Count(string(out), "\x1e") != len(entries) {
		return nil, errors.New("提交记录含特殊分隔符，请手写说明")
	}
	if len(entries) > maxLog {
		return nil, errors.New("超过 500 个提交，请缩小范围后再生成说明")
	}
	return entries, nil
}

// releaseHints 接收 tasks（项目内可见任务）和 commits（指定范围），返回去重的候选列表，无错误。
// 只匹配已采纳的交付或仍有效的手工提交引用。提交消息中碰巧出现的任务号不能推导出已经交付。
func releaseHints(tasks []Task, commits []Commit) []releaseTaskHint {
	included := map[string]bool{}
	for _, c := range commits {
		included[c.SHA] = true
	}
	result := []releaseTaskHint{}
	for _, task := range tasks {
		if task.Work == nil {
			continue
		}
		matched := false
		for sha := range task.Work.Deliveries {
			if included[sha] {
				matched = true
				break
			}
		}
		for _, ref := range task.Work.Development {
			sha, ok := strings.CutPrefix(ref.Value, "commit:")
			if ok && ref.Version%2 == 1 && included[sha] {
				matched = true
				break
			}
		}
		if matched {
			result = append(result, releaseTaskHint{ID: task.ID, Number: task.Number, Title: task.Title})
		}
	}
	return result
}

// handleReleaseChanges 接收 w（响应流）、r（项目及预览来源和范围），无 Go 返回值。来源漂移、读取失败或范围无效时返回错误。
// 先读 Git，再由项目仓储短事务获取可见任务。二者不共享锁，候选只作说明参考，不赋予写入、关单或发布权限。
func (m *Module) handleReleaseChanges(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	in := releaseRequest{Source: q.Get("source_key"), Plan: release.Plan{Target: q.Get("target"), ProjectID: p.ID}}
	in.access = releaseAccess{window: window, request: r, previewOnly: true}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	if _, _, err := m.verifyReleaseTarget(ctx, dir, p, in); err != nil {
		writeErr(w, 409, err)
		return
	}
	view := releaseChanges{From: q.Get("from"), To: q.Get("to")}
	commits, err := releaseCommits(ctx, dir, view.From, view.To)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	tasks, err := m.st.ListTasks(TaskFilter{ProjectID: p.ID})
	if err != nil {
		storeErr(w, err)
		return
	}
	groups, level := groupCommits(commits)
	view.Count, view.Level, view.Notes = len(commits), level, changelog(groups)
	view.Tasks = releaseHints(tasks, commits)
	// 读取历史与任务可能跨过仓库重绑。返回任务标题前重新核对来源，避免将旧仓库的候选采纳到新计划。
	if _, _, err := m.verifyReleaseTarget(ctx, dir, p, in); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, view)
}
