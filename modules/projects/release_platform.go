// 平台发布适配器只在明确查询目标后单次外发。模糊结果保留本机回执，后续只能先核实。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"dashbord/modules/projects/domain/release"
)

// platformVersion 只读取与计划核对及安全跳转所需的字段，缺少布尔值不能当作平台已返回 false。
type platformVersion struct {
	Tag         string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	Description string `json:"description"`
	Draft       *bool  `json:"draft"`
	Prerelease  *bool  `json:"prerelease"`
	URL         string `json:"html_url"`
	Links       struct {
		Self string `json:"self"`
	} `json:"_links"`
	Commit struct {
		ID string `json:"id"`
	} `json:"commit"`
}

// verify 使用 rr（ResolvedRemote）和 p（release.Plan）核实平台实际记录，返回已净化的网页链接或不一致错误。
// GitLab 直接提供提交，其他平台以外层 Git 解引用为准。忽略平台对说明换行的标准化。
func (v platformVersion) verify(rr ResolvedRemote, p release.Plan) (string, error) {
	body, link := v.Body, v.URL
	match := v.Draft != nil && v.Prerelease != nil && *v.Draft == p.Draft && *v.Prerelease == p.Prerelease
	if rr.Provider == GitProviderGitLab {
		body, link = v.Description, v.Links.Self
		match = v.Commit.ID == p.SHA && !p.Draft
		if link == "" {
			link = rr.WebURL + "/-/releases/" + url.PathEscape(p.Version)
		}
	}
	if !match || v.Tag != p.Version || v.Name != p.Version || strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")) != strings.ReplaceAll(p.Notes, "\r\n", "\n") {
		return "", errors.New("平台已有同名版本，但提交、说明或发布选项与计划不符，请人工核对")
	}
	return collabWebURL(link), nil
}

// lookupRelease 在 ctx（context.Context）下按 rr（ResolvedRemote）、base（string，发布集合）及 p（release.Plan）查询。
// 返回已确认的链接、是否存在和错误。平台查询失败、返回格式错误或草稿分页不完整时禁止外发。
func (m *Module) lookupRelease(ctx context.Context, rr ResolvedRemote, base string, p release.Plan) (string, bool, error) {
	endpoint := base + "/tags/" + url.PathEscape(p.Version)
	if rr.Provider == GitProviderGitLab {
		endpoint = base + "/" + url.PathEscape(p.Version)
	}
	raw, status, err := m.platformRequest(ctx, rr, http.MethodGet, endpoint, nil, true)
	if status == http.StatusOK && err == nil {
		var found platformVersion
		if json.Unmarshal(raw, &found) != nil {
			return "", false, errors.New("平台版本响应无效")
		}
		link, err := found.verify(rr, p)
		return link, true, err
	}
	if status != http.StatusNotFound {
		return "", false, errors.New("无法确认平台版本，请检查连接和访问权限")
	}
	if rr.Provider == GitProviderGitLab {
		return "", false, nil
	}
	// GitHub 按标签查询可能漏掉未发布的草稿。以同一账号读取列表直至空页，超过预算时停止而非猜测不存在。
	for page := 1; page <= 20; page++ {
		query := fmt.Sprintf("%s?page=%d&per_page=100&limit=100", base, page)
		raw, code, err := m.platformRequest(ctx, rr, http.MethodGet, query, nil, true)
		var versions []platformVersion
		if err != nil || code != http.StatusOK || json.Unmarshal(raw, &versions) != nil || versions == nil {
			return "", false, errors.New("无法核对平台草稿，请检查权限")
		}
		if len(versions) == 0 {
			return "", false, nil
		}
		for _, v := range versions {
			if v.Tag == p.Version {
				link, err := v.verify(rr, p)
				return link, true, err
			}
		}
	}
	return "", false, errors.New("版本列表过长，无法排除已有草稿，请人工核对")
}

// publishVersion 使用 ctx（context.Context）、rr（ResolvedRemote）、p（release.Plan）、key（string）和 before（releaseReceipt）
// 执行平台步骤。check（func() error）在外发前重新验证提交。返回链接、是否复用及错误，写入超时后只查询。
func (m *Module) publishVersion(ctx context.Context, rr ResolvedRemote, p release.Plan, key string, before releaseReceipt, check func() error) (string, bool, error) {
	endpoint, err := m.platformRepoEndpoint(rr)
	if err != nil {
		return "", false, err
	}
	base := endpoint + "/releases"
	link, found, err := m.lookupRelease(ctx, rr, base, p)
	if err != nil {
		return "", false, err
	}
	reused := found
	if !found {
		if before.Platform != "" {
			return "", false, errors.New("此前平台请求的结果仍待核实，请人工核对，未重复创建")
		}
		if err := check(); err != nil {
			return "", false, err
		}
		pending := before
		pending.Platform = "pending"
		if err := m.st.recordReleaseReceipt(key, before, pending); err != nil {
			return "", false, err
		}
		body := map[string]any{"tag_name": p.Version, "name": p.Version, "body": p.Notes, "draft": p.Draft, "prerelease": p.Prerelease, "target_commitish": p.SHA}
		if rr.Provider == GitProviderGitLab {
			body = map[string]any{"tag_name": p.Version, "name": p.Version, "description": p.Notes}
		}
		// 即使返回成功也重新读取平台事实。可明确判定未受理的请求才解除占用，其余情况保留待核实状态。
		_, code, _ := m.platformRequest(ctx, rr, http.MethodPost, base, body, true)
		link, found, err = m.lookupRelease(ctx, rr, base, p)
		if !found || err != nil {
			switch code {
			case 400, 401, 403, 404, 422, 429:
				if saveErr := m.st.recordReleaseReceipt(key, pending, before); saveErr != nil {
					return "", false, saveErr
				}
				return "", false, fmt.Errorf("平台拒绝创建版本（%d），请核对权限和计划", code)
			}
			return "", false, errors.New("平台发布结果待核实，请稍后核对，未重复创建")
		}
		before = pending
	}
	if before.Platform != "done" {
		done := before
		done.Platform = "done"
		if err := m.st.recordReleaseReceipt(key, before, done); err != nil {
			return "", false, errors.New("平台版本已核实，本机回执未写入，请重新核对")
		}
	}
	return link, reused, nil
}
