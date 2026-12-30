// 评审和构建的任务反查由项目模块提供。匹配用户已确认的关联，不根据分支、提交或平台成功状态推测验收。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// developmentQuery 仅定位已展示的平台行。对象编号使用十进制字符串，避免浏览器数字舍入到另一条运行。
type developmentQuery struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Object string `json:"object_id"`
	Page   string `json:"page"`
	After  string `json:"after,omitempty"`
	Scope  string `json:"scope,omitempty"`
}

// developmentTask 是任务抽屉所需的最小投影。关联键不含网页地址，任务正文、平台凭据和运行结果都不进入响应。
type developmentTask struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	Key    string `json:"key"`
	Manual bool   `json:"manual,omitempty"`
}

// developmentTaskPage 记录本次可核对的匹配方式。某类身份不可用时，空列表也不能用来断言所有任务都没有关联。
type developmentTaskPage struct {
	Tasks    []developmentTask `json:"tasks"`
	Scope    string            `json:"scope"`
	Next     string            `json:"next,omitempty"`
	Platform bool              `json:"platform"`
	Manual   bool              `json:"manual"`
}

var errDevelopmentSource = errors.New("任务关联来源已变化，请刷新列表并重新核对")

// developmentPage 接收 base（已净化且无尾斜线的仓库地址）与 page（平台网页），返回是否为仓库下的具体页面。
// 禁止凭据、查询串和解码后的路径穿越。首页回退只用于用户查看，不允许伪装成独立对象。
func developmentPage(base, page string) bool {
	if base == "" || !strings.HasPrefix(page, base+"/") || collabWebURL(page) != page {
		return false
	}
	suffix, err := url.PathUnescape(strings.TrimPrefix(page, base+"/"))
	if err != nil || strings.Contains(suffix, "\\") || strings.HasPrefix(suffix, "/") {
		return false
	}
	suffix = strings.TrimSuffix(suffix, "/")
	return suffix != "" && suffix != "." && suffix != ".." && !strings.HasPrefix(suffix, "../") && path.Clean(suffix) == suffix
}

// taskCandidates 接收 rr（已绑定仓库）、rows（同一页平台行）及 identify（提取网页和对象编号的函数）。
// 返回可选行和网页到对象编号的映射，无错误。仓库首页和同页指向多个对象的网页都不能作为候选。
// 映射仅在当前请求内构造，不修改轮询缓存。对象编号缺失但网页唯一时仍允许用户手动确认页面。
func taskCandidates[T any](rr ResolvedRemote, rows []T, identify func(T) (string, int64)) ([]T, map[string]int64) {
	base := strings.TrimRight(collabWebURL(rr.WebURL), "/")
	objects := make(map[string]int64)
	for _, row := range rows {
		page, id := identify(row)
		if !developmentPage(base, page) {
			continue
		}
		if old, exists := objects[page]; exists && old != id {
			// 保留冲突标记直至扫描结束，第三次遇到同一地址不能使它重新成为唯一对象。
			id = -1
		}
		objects[page] = id
	}
	out := make([]T, 0, len(rows))
	for _, row := range rows {
		page, _ := identify(row)
		if id, exists := objects[page]; exists && id >= 0 {
			out = append(out, row)
		}
	}
	return out, objects
}

// developmentKeys 以 ctx（读取期限）、p（当前项目）和 q（选中的评审或构建）计算平台键与手工键。
// 返回两个独立键和来源错误。只有按下查看按钮才读取仓库身份，列表自动刷新不触发此请求。
// 仅访问项目已配置的平台仓库 API，不向浏览器传入的网页地址发出请求，也不接受查询参数中的账号。
func (m *Module) developmentKeys(ctx context.Context, p *Project, q developmentQuery) (string, string, error) {
	var rr ResolvedRemote
	switch q.Kind {
	case "ci":
		var err error
		rr, err = m.ciListTarget(ctx, p, q.Source)
		if err != nil {
			return "", "", errDevelopmentSource
		}
	case "review":
		rr = m.resolveProjectRemote(ctx, p)
		if rr.Provider == "" || rr.RepoPath == "" || repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, p.RepoRemote) != q.Source {
			return "", "", errDevelopmentSource
		}
	default:
		return "", "", errDevelopmentSource
	}
	// CI 列表在原链接失效时显示仓库首页。该地址可能对应多次运行，绝不能用作手工关联。
	manual := ""
	if developmentPage(strings.TrimRight(collabWebURL(rr.WebURL), "/"), q.Page) {
		manual = board.ManualDevelopmentID(q.Kind, q.Page)
	}
	platform := ""
	if q.Object != "" {
		object, err := strconv.ParseInt(q.Object, 10, 64)
		if err != nil || object <= 0 || strconv.FormatInt(object, 10) != q.Object {
			return "", "", errDevelopmentSource
		}
		// 固定凭据、禁止重定向。通信失败只影响平台身份，手工页面仍可单独核对，绝不把手工命中标为平台确认。
		remote, cancel := context.WithTimeout(ctx, 4*time.Second)
		_, repo, err := m.issueRepoIdentity(remote, rr, true)
		cancel()
		if err == nil {
			if key := repository.DevelopmentID(q.Kind, p.ID, rr.Provider, rr.BaseURL, repo, object); key != "" {
				platform = q.Kind + ":" + key
			}
		}
	}
	if platform == "" && manual == "" {
		return "", "", errors.New("未能核对平台身份或完整页面，请刷新后重试")
	}
	// 远端读取不持有 SQLite 连接。账号切换或平台配置变更后不能发布上一次读取的结果。
	current := m.resolveProjectRemote(ctx, p)
	if current != rr {
		return "", "", errDevelopmentSource
	}
	return platform, manual, ctx.Err()
}

// linkedDevelopmentTasks 接收 ctx（请求期限）、p（来源快照）、q（查询）与 platform、manual（经校验的关联键）。
// 返回按任务 ID 排序的可见结果或来源、分页及数据库错误。只读事务同时核对本项目绑定并查询任务，无写锁、无出站。
// 同时保留平台与手工关联时每个任务只出现一次，优先导航至精确的平台身份。每次多取一条判断是否有下一页。
func (s *Store) linkedDevelopmentTasks(ctx context.Context, p *Project, q developmentQuery, platform, manual string) (developmentTaskPage, error) {
	var zero developmentTaskPage
	scope := releaseDigest("projects.development.tasks.v1", p.ID, q.Kind, q.Source, q.Object, platform, manual)
	if platform == "" && manual == "" || len(q.After) > 128 || strings.ContainsRune(q.After, 0) || (q.After != "" || q.Scope != "") && q.Scope != scope {
		return zero, errDevelopmentSource
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	var remote, repo, account string
	err = tx.QueryRowContext(ctx, "SELECT repo_remote,github_repo,git_account_id FROM projects_live_items WHERE id=?", p.ID).Scan(&remote, &repo, &account)
	if err != nil || repository.PortableRemote(remote) != p.RepoRemote || repository.GitHubSlug(repo) != p.GithubRepo || account != p.GitAccountID {
		return zero, errDevelopmentSource
	}
	// jsonPath 接收 key（服务端生成的身份），返回只读 JSON 路径，无错误。路径始终通过绑定参数传入。
	jsonPath := func(key string) string { return `$.development."` + key + `"` }
	// 同时检查版本和展示值，避免异常历史数据仅凭键名命中。平台对象更名后地址可能变化，
	// 只核对稳定前缀；手工记录没有平台身份，必须核对完整原文。先应用项目与游标，再解析候选任务。
	rows, err := tx.QueryContext(ctx, `WITH candidates AS (
 SELECT id,number,title,
  COALESCE(?3<>'' AND json_type(work_json,?4||'.version')='integer'
   AND json_extract(work_json,?4||'.version') BETWEEN 1 AND 4294967295
   AND json_extract(work_json,?4||'.version')%2=1
   AND instr(json_extract(work_json,?4||'.value'),?3||':https://')=1,0) AS exact_match,
  (?5<>'' AND json_type(work_json,?6||'.version')='integer'
   AND json_extract(work_json,?6||'.version') BETWEEN 1 AND 4294967295
   AND json_extract(work_json,?6||'.version')%2=1
   AND json_extract(work_json,?6||'.value')=?7) AS page_match
 FROM projects_live_tasks WHERE project_id=?1 AND id>?2)
 SELECT id,number,title,exact_match FROM candidates
 WHERE exact_match OR page_match ORDER BY id LIMIT ?8`, p.ID, q.After, platform, jsonPath(platform),
		manual, jsonPath(manual), q.Kind+":"+q.Page, activityPageSize+1)
	if err != nil {
		return zero, err
	}
	defer rows.Close()
	out := developmentTaskPage{Tasks: []developmentTask{}, Scope: scope, Platform: platform != "", Manual: manual != ""}
	for rows.Next() {
		var item developmentTask
		var exact bool
		if err := rows.Scan(&item.ID, &item.Number, &item.Title, &exact); err != nil {
			return zero, err
		}
		if len(out.Tasks) == activityPageSize {
			out.Next = out.Tasks[len(out.Tasks)-1].ID
			break
		}
		item.Key = platform
		if !exact {
			item.Key = manual
			item.Manual = true
		}
		out.Tasks = append(out.Tasks, item)
	}
	if err := rows.Err(); err != nil {
		return zero, err
	}
	if err := rows.Close(); err != nil {
		return zero, err
	}
	return out, tx.Commit()
}

// handleDevelopmentTasks 接收 w（响应写入器）与 r（选中的平台对象和分页位置），无返回值。
// 只读 POST 避免网页和定位信息写入请求地址。超时与改绑均撤下旧列表，用户可重新读取，不执行任务保存或平台写入。
func (m *Module) handleDevelopmentTasks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var q developmentQuery
	if !decode(w, r, &q) {
		return
	}
	if len(q.Scope) > 64 || len(q.After) > 128 || len(q.Page) > 2048 || len(q.Source) != 64 || len(q.Object) > 19 {
		writeErr(w, 400, errDevelopmentSource)
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	platform, manual, err := m.developmentKeys(ctx, p, q)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	page, err := m.st.linkedDevelopmentTasks(ctx, p, q, platform, manual)
	if err != nil || ctx.Err() != nil {
		writeErr(w, 409, errDevelopmentSource)
		return
	}
	writeJSON(w, 200, page)
}
