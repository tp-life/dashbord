// 评审差异读取只依赖平台和当前账号。返回的代码、行坐标和分支规则都是瞬时快照，不参与同步和备份。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/projects/domain/repository"
)

// reviewDiffRefs 是 GitLab 差异版本的三个提交，不用当前目标分支提交冒充产生差异时的起点。
type reviewDiffRefs struct {
	Base  string `json:"base_sha"`
	Head  string `json:"head_sha"`
	Start string `json:"start_sha"`
}

// reviewDiffFile 用平台给出的文件名展示差异。缺失或截断时只展示路径，禁止操作不可验证的行。
type reviewDiffFile struct {
	Path  string                  `json:"path"`
	Old   string                  `json:"old_path"`
	Lines []repository.ReviewLine `json:"lines,omitempty"`
}

// reviewDiffPage 限制一次展示的文件和代码量。没有更多页也不能证明平台已返回全部文件。
type reviewDiffPage struct {
	Files []reviewDiffFile `json:"files"`
	More  bool             `json:"more"`
	Base  string           `json:"base"`
	Head  string           `json:"head"`
}

// reviewPatch 接收 GitHub 与 GitLab 的文件差异，Gitea 原始差异先拆成相同结构。
type reviewPatch struct {
	Filename, Patch, Diff string
	Previous              string `json:"previous_filename"`
	Old                   string `json:"old_path"`
	New                   string `json:"new_path"`
	Collapsed             bool
	TooLarge              bool `json:"too_large"`
}

// handleReviewRead 以 w（响应流）、r（请求）、id（项目）、n（编号）、step（读取类型）返回差异或规则，无返回值。
// 和确认共用来源核验，但不分配票据。只读项目查询无需事务，平台失败返回脱敏提示。
func (m *Module) handleReviewRead(w http.ResponseWriter, r *http.Request, id string, n int, step string) {
	// 差异、账号可见的保护规则及失败响应都只在当前授权窗口使用，禁止代理或浏览器缓存后跨身份展示。
	w.Header().Set("Cache-Control", "private, no-store")
	owner := m.windowReader(r)
	var in struct {
		repository.ReviewIntent
		Page int `json:"page"`
	}
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	if owner == "" || owner != m.windowReader(r) || r.Context().Err() != nil {
		writeErr(w, 409, errors.New("评审访问范围已变化，请刷新列表"))
		return
	}
	p, err := m.st.GetProject(id)
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	plan, err := m.reviewAccount(ctx, p, in.Source)
	var d reviewDetail
	if err == nil {
		err = m.reviewSubject(ctx, id, &plan, n, in.ReviewIntent, &d)
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	// 两种只读结果均可跨多个平台请求。返回浏览器前复核项目绑定，不能让旧账号的结果进入新窗口。
	var result any
	if step == "policy" {
		result = m.reviewRules(ctx, plan, d)
		err = m.verifyReviewSnapshot(ctx, plan, d)
	} else {
		result, err = m.reviewDiff(ctx, plan, d, in.Page)
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if !m.reviewBindingCurrent(ctx, p, plan.remote) || ctx.Err() != nil || owner != m.windowReader(r) {
		writeErr(w, 409, errors.New("项目或平台账号已变化，请刷新列表"))
		return
	}
	writeJSON(w, 200, result)
}

// reviewDiff 接收 ctx（时限）、plan（已核验请求）、d（平台详情）和 page（文件页码），返回可定位的行或过期错误。
// 平台文件列表按编号读取，读取前后都要核对同一差异版本，避免把新版本的行号绑定到旧提交。
func (m *Module) reviewDiff(ctx context.Context, plan reviewPlan, d reviewDetail, page int) (reviewDiffPage, error) {
	const size = 20
	v := plan.preview
	result := reviewDiffPage{Files: []reviewDiffFile{}, Base: v.Base, Head: v.Head}
	if page < 1 || page > 10000 {
		return result, errors.New("无效的差异页码")
	}
	rr := plan.remote
	var raw []reviewPatch
	var err error
	if rr.Provider == GitProviderGitea {
		// Gitea 文件列表不带补丁，按固定 API 读取原始差异，达到读取上限时整页拒绝，不能拿截断片段定位。
		data, status, readErr := m.platformRequest(ctx, rr, http.MethodGet, plan.detailURL+".diff", nil, true)
		if readErr != nil || status != 200 || len(data) >= 4<<20 || !utf8.Valid(data) {
			return result, errors.New("平台差异不可用或过大，请到平台查看")
		}
		raw, result.More = giteaReviewPage(string(data), page, size)
	} else {
		path := "/files"
		if rr.Provider == GitProviderGitLab {
			if d.Refs.Head != v.Head || !reviewSHA.MatchString(d.Refs.Base) || !reviewSHA.MatchString(d.Refs.Start) {
				return result, errors.New("平台尚未生成当前提交的差异，请稍后刷新")
			}
			path = "/diffs"
		}
		endpoint := plan.detailURL + path + "?page=" + strconv.Itoa(page) + "&per_page=" + strconv.Itoa(size)
		if err = m.reviewRead(ctx, rr, endpoint, &raw); err != nil {
			return result, err
		}
		result.More = len(raw) >= size
	}
	if err = m.verifyReviewSnapshot(ctx, plan, d); err != nil {
		return result, err
	}
	version, err := partialDigest(plan.repoID, d.ID, v.From, v.To, v.Head, v.Base, d.Refs)
	if err != nil {
		return result, err
	}
	budget := 4 << 20
	remaining := 6000
	for _, f := range raw {
		path, old, patch := f.Filename, f.Previous, f.Patch
		if rr.Provider == GitProviderGitLab {
			path, old, patch = f.New, f.Old, f.Diff
		}
		if old == "" {
			old = path
		}
		file := reviewDiffFile{Path: path, Old: old}
		// 行坐标包含路径。限制路径与行数的乘积，避免长路径在逐行 JSON 中放大响应。
		cost := (len(path) + len(old) + 256) * (strings.Count(patch, "\n") + 1)
		if !f.Collapsed && !f.TooLarge && patch != "" && remaining > 0 && cost <= budget {
			budget -= cost
			anchor := repository.ReviewAnchor{Page: page, Path: path, OldPath: old, Head: v.Head, Base: v.Base, Version: version}
			rows, parseErr := repository.ReviewLines(anchor, patch)
			if parseErr == nil && len(rows) <= remaining {
				file.Lines = rows
				remaining -= len(rows)
			}
		}
		result.Files = append(result.Files, file)
	}
	return result, nil
}

// giteaReviewPage 接收 raw（完整统一差异）、page（页码）和 size（每页文件数），返回文件及翻页标志。
// 只从独立的旧、新文件头读路径，不按空格拆分。二进制与无差异块的重命名只展示提示。
func giteaReviewPage(raw string, page, size int) ([]reviewPatch, bool) {
	blocks := strings.Split("\n"+raw, "\ndiff --git ")[1:]
	end := min(page*size, len(blocks))
	var files []reviewPatch
	for i := (page - 1) * size; i < end; i++ {
		block := blocks[i]
		meta, patch, ok := strings.Cut(block, "\n@@ ")
		f := reviewPatch{Filename: "无法定位的文件"}
		if ok {
			_, paths, has := strings.Cut(meta, "\n--- ")
			old, next, pair := strings.Cut(paths, "\n+++ ")
			if has && pair {
				a, b := reviewDiffPath(old, "a/"), reviewDiffPath(next, "b/")
				if old == "/dev/null" {
					a = b
				}
				if next == "/dev/null" {
					b = a
				}
				if a != "" && b != "" {
					f = reviewPatch{Previous: a, Filename: b, Patch: "@@ " + patch}
				}
			}
		}
		files = append(files, f)
	}
	return files, len(blocks) > end
}

// reviewDiffPath 接收 raw（Git 文件头）和 prefix（旧或新侧前缀），返回原始 UTF-8 路径，无法无损解码时返回空。
func reviewDiffPath(raw, prefix string) string {
	raw = strings.TrimSuffix(raw, "\t")
	if strings.HasPrefix(raw, "\"") {
		path, err := strconv.Unquote(raw)
		if err != nil {
			return ""
		}
		raw = path
	}
	if !strings.HasPrefix(raw, prefix) || !utf8.ValidString(raw) {
		return ""
	}
	return strings.TrimPrefix(raw, prefix)
}
