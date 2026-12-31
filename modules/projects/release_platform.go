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
		match = v.Commit.ID == p.SHA && !p.Draft && !p.Prerelease
		if link == "" {
			link = rr.WebURL + "/-/releases/" + url.PathEscape(p.Version)
		}
	}
	if !match || v.Tag != p.Version || v.Name != p.Version || strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")) != strings.ReplaceAll(p.Notes, "\r\n", "\n") {
		return "", errors.New("平台已有同名版本，但提交、说明或发布选项与计划不符，请人工核对")
	}
	// 版本内容核对成功也不能信任平台返回的任意跳转地址。没有本仓库下的详情链接时只展示已核实步骤。
	return repositoryWebLink(rr, link), nil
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

// publishVersion 接收 ctx（执行期限）、proof（已核实的标签和仓库）、key（回执目标）和 before（旧回执）。
// 返回平台链接、是否复用及错误。只有此执行入口可以首次创建版本，核对入口不经过本函数。
func (m *Module) publishVersion(ctx context.Context, proof releaseProof, key string, before releaseReceipt) (string, bool, error) {
	rr, p := proof.rr, proof.in.Plan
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
		if err := m.checkReleaseTags(ctx, proof); err != nil {
			return "", false, err
		}
		pending := before
		pending.Platform = "pending"
		if err := m.st.updatePlatformReceipt(ctx, proof.project, p, before, "pending"); err != nil {
			return "", false, err
		}
		body := map[string]any{"tag_name": p.Version, "name": p.Version, "body": p.Notes, "draft": p.Draft, "prerelease": p.Prerelease, "target_commitish": p.SHA}
		if rr.Provider == GitProviderGitLab {
			body = map[string]any{"tag_name": p.Version, "name": p.Version, "description": p.Notes}
		}
		// 即使返回成功也重新读取平台事实。可明确判定未受理的请求才解除占用，其余情况保留待核实状态。
		_, code, sendErr := m.platformRequest(ctx, rr, http.MethodPost, base, body, true)
		if sendErr == errPlatformDispatchDenied {
			// 请求在进入传输层之前被拦截。按原回执条件撤销刚登记的占位，不能覆盖并发核对的结果。
			// 传输层报错时不能走这条路径，平台可能已经创建了版本。
			if err := m.st.recordReleaseReceipt(key, pending, before); err != nil {
				return "", false, err
			}
			return "", false, errPlatformDispatchDenied
		}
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
	// 平台返回相同内容不代表查询期间标签没有改变。原有版本和刚刚创建的版本必须通过同一终检。
	if err := m.completePlatformReceipt(ctx, proof, before); err != nil {
		return "", false, err
	}
	return link, reused, nil
}
