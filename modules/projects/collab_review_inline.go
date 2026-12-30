// 行内审查发送前只信任服务端重建的差异位置。外部接口没有通用的原子版本锁，回执不确定时必须到平台核对。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"dashbord/modules/projects/domain/repository"
)

// ensureNoPendingReview 接收 ctx（限时上下文）和 plan（固定账号），返回是否可独立提交 Gitea 评审的错误。
// Gitea 发布评审时会一并提交当前账号的待发评论。分页可能隐藏其他用户的草稿，因此按总数核对，缺页时不猜测。
func (m *Module) ensureNoPendingReview(ctx context.Context, plan reviewPlan) error {
	unavailable := errors.New("无法完整核对 Gitea 待发评审，请前往平台处理")
	total := -1
	seen := map[int64]bool{}
	for page := 1; page <= 10; page++ {
		var hdr http.Header
		raw, status, err := m.platformRequestHeaders(ctx, plan.remote, http.MethodGet, plan.detailURL+"/reviews?limit=50&page="+strconv.Itoa(page), nil, true, &hdr)
		var entries []struct {
			ID    int64
			State string
			User  reviewUser
		}
		count, parseErr := strconv.Atoi(hdr.Get("X-Total-Count"))
		if err != nil || status != 200 || parseErr != nil || count < 0 || total >= 0 && total != count || json.Unmarshal(raw, &entries) != nil {
			return unavailable
		}
		total = count
		for _, e := range entries {
			if e.ID <= 0 || seen[e.ID] {
				return unavailable
			}
			seen[e.ID] = true
			if e.State == "PENDING" && (e.User.ID == plan.actor || e.User.ID == 0) {
				return errors.New("Gitea 仍有待提交的评审，请先在平台处理，避免一起发出")
			}
		}
		if len(seen) == total {
			return nil
		}
		if len(entries) == 0 {
			break
		}
	}
	return unavailable
}

// inlineEndpoint 根据已核验的平台返回评论固定地址，无参数及错误。平台链接和用户文本都不参与拼接。
func (p reviewPlan) inlineEndpoint() string {
	switch p.remote.Provider {
	case GitProviderGitLab:
		return p.detailURL + "/discussions"
	case GitProviderGitea:
		return p.detailURL + "/reviews"
	default:
		return p.detailURL + "/comments"
	}
}

// inlinePayload 接收 body（原始评论），返回平台定位负载，无额外错误。调用前必须已经按当前版本唯一命中该行。
// 删除行只能使用旧坐标，新增行只能使用新坐标，不能把另一侧无法验证的行号当成零发送。
func (p reviewPlan) inlinePayload(body string) map[string]any {
	a := p.preview.Line.Anchor
	switch p.remote.Provider {
	case GitProviderGitLab:
		position := map[string]any{"base_sha": p.refs.Base, "start_sha": p.refs.Start, "head_sha": p.refs.Head, "position_type": "text", "old_path": a.OldPath, "new_path": a.Path}
		if a.Side == "LEFT" {
			position["old_line"] = a.Line
		} else {
			position["new_line"] = a.Line
		}
		return map[string]any{"body": body, "position": position}
	case GitProviderGitea:
		comment := map[string]any{"body": body, "path": a.Path}
		if a.Side == "LEFT" {
			comment["old_position"] = a.Line
		} else {
			comment["new_position"] = a.Line
		}
		return map[string]any{"commit_id": a.Head, "event": "COMMENT", "comments": []any{comment}}
	default:
		return map[string]any{"body": body, "commit_id": a.Head, "path": a.Path, "side": a.Side, "line": a.Line}
	}
}

// acceptedInline 接收 in（用户原文和坐标）及 raw（平台响应），返回是否确认成功，缺失字段或解析失败返回 false。
// 普通评论回执不能被当作行内回执。GitLab 核对差异位置，GitHub 核对左右侧，Gitea 还需确认只发布了一条代码评论。
func (p reviewPlan) acceptedInline(in repository.ReviewIntent, raw []byte) bool {
	a := in.Anchor
	var response struct {
		User                    reviewUser
		Commit                  string `json:"commit_id"`
		Path, Side, Body, State string
		ID                      json.RawMessage
		Line                    int
		Count                   int `json:"comments_count"`
		Notes                   []struct {
			ID       int64
			Author   reviewUser
			Body     string
			Position struct {
				reviewDiffRefs
				New     string `json:"new_path"`
				Old     string `json:"old_path"`
				NewLine int    `json:"new_line"`
				OldLine int    `json:"old_line"`
			}
		}
	}
	if a == nil || json.Unmarshal(raw, &response) != nil {
		return false
	}
	if p.remote.Provider == GitProviderGitLab {
		if len(response.Notes) != 1 {
			return false
		}
		note := response.Notes[0]
		pos := note.Position
		return note.ID > 0 && note.Author.ID == p.actor && note.Body == in.Body && pos.reviewDiffRefs == p.refs && pos.New == a.Path && pos.Old == a.OldPath &&
			(a.Side == "LEFT" && pos.OldLine == a.Line || a.Side == "RIGHT" && pos.NewLine == a.Line)
	}
	var id int64
	if json.Unmarshal(response.ID, &id) != nil || id <= 0 || response.User.ID != p.actor || response.Commit != a.Head {
		return false
	}
	if p.remote.Provider == GitProviderGitea {
		return response.State == "COMMENT" && response.Count == 1
	}
	return response.Body == in.Body && response.Path == a.Path && response.Side == a.Side && response.Line == a.Line
}
