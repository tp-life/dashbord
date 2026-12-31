// 远端作业和产物只提供只读证据。平台持有实际包和下载权限，本模块不保存签名下载地址或日志副本。
package projects

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dashbord/modules/hostkit/safetext"
	"github.com/go-chi/chi/v5"
)

// ciArtifact 描述平台保管的构建产物。过期时间为空表示上游未提供，不能据此推断永久可用。
type ciArtifact struct {
	Name    string     `json:"name"`
	Bytes   int64      `json:"size_in_bytes"`
	Expired bool       `json:"expired"`
	Expires *time.Time `json:"expires_at,omitempty"`
	Digest  string     `json:"digest,omitempty"`
	Job     string     `json:"job,omitempty"`
}

// ciWebLink 接收 rr（已绑定平台）和 raw（平台提供的网页），返回去除签名及认证信息的同仓库地址，异常链接回退到仓库首页。
func ciWebLink(rr ResolvedRemote, raw string) string {
	if link := repositoryWebLink(rr, raw); link != "" {
		return link
	}
	return strings.TrimRight(collabWebURL(rr.WebURL), "/")
}

// repositoryWebLink 接收 rr（已绑定仓库）与 raw（平台返回的详情网址），返回净化后链接，无法确认归属时返回空串。
// 浏览器先解释编码过的点路径再导航。同名仓库前缀、上级路径和反斜线都不能作为本仓库下的证据链接。
func repositoryWebLink(rr ResolvedRemote, raw string) string {
	base := strings.TrimRight(collabWebURL(rr.WebURL), "/")
	link := collabWebURL(raw)
	if base == "" || !strings.HasPrefix(link, base+"/") {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil || strings.Contains(u.Path, "\\") {
		return ""
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return ""
		}
	}
	return link
}

// readCILog 接收 body（远端响应流），返回已过滤文本、是否截断和读取错误。限制上游读取和页面行数，
// 超长响应只展示安全前缀，丢弃截断半行，避免从密钥块中段开始过滤。先排除多行密钥，再截取完整行过滤。
func readCILog(body io.Reader) (string, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxLogBytes+1))
	if err != nil {
		return "", false, errors.New("作业日志读取中断")
	}
	cut := len(raw) > maxLogBytes
	if cut {
		end := bytes.LastIndexByte(raw[:maxLogBytes], '\n')
		if end < 0 {
			return "[已隐去]", true, nil
		}
		raw = raw[:end]
	}
	// 极多空行也会放大分割后的内存。保留完整行之前先检查整个读取范围，避免丢失多行密钥起始标志。
	if bytes.Contains(raw, []byte("-----BEGIN")) || bytes.Contains(raw, []byte("-----END")) {
		return "[已隐去]", cut, nil
	}
	const maxLines = 5000
	// 结尾的换行只结束最后一行。中间的空行仍独占行号，正好 5000 行时不应误判为截断。
	end := len(raw) - 1
	if end >= 0 && raw[end] == '\n' {
		end--
	}
	for i, lines := end, 1; i >= 0; i-- {
		if raw[i] != '\n' {
			continue
		}
		if lines == maxLines {
			raw = raw[i+1:]
			cut = true
			break
		}
		lines++
	}
	return safetext.Clean(string(raw)), cut, nil
}

// handleCIArtifacts 接收响应 w 和运行请求 r，无返回值。仅 GitHub 另取产物清单，GitLab 的产物随作业返回。
// 列表与下载分离，平台不可达时保留其它作业信息，超过首批上限明确标识，避免将不完整结果当作全部。
func (m *Module) handleCIArtifacts(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "no-store")
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	id, err := idParam(r, "rid")
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	source := ciEvidenceSource(r)
	rr, err := m.ciTarget(r.Context(), p, source)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if rr.Provider != GitProviderGitHub {
		writeErr(w, 400, errors.New("请从作业或平台查看产物"))
		return
	}
	base, err := m.platformRepoEndpoint(rr)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	result, err := m.githubArtifacts(r.Context(), rr, base, id)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	// 远端请求返回前可能已切换账号，不能把上一授权下取得的产物名称交给当前窗口。
	if !m.currentCISource(r.Context(), p.ID, source, rr, false) || !window.current(m, r) {
		writeErr(w, http.StatusConflict, errors.New("CI 来源已变化，请刷新运行后再查产物"))
		return
	}
	writeJSON(w, 200, result)
}

// ciArtifactPage 限定同一运行的首批平台元数据，缺少总量时调用方应按可能不完整展示。
type ciArtifactPage struct {
	Total     int          `json:"total_count"`
	Artifacts []ciArtifact `json:"artifacts"`
}

// githubArtifacts 接收 ctx（取消上下文）、rr（已授权账号）、base（仓库接口）与 id（运行编号）。
// 返回首批产物或读取、格式错误。复盘和 CI 详情共用固定身份的只读请求，不请求下载地址。
func (m *Module) githubArtifacts(ctx context.Context, rr ResolvedRemote, base string, id int64) (ciArtifactPage, error) {
	var result ciArtifactPage
	raw, err := m.ciRequest(ctx, rr, http.MethodGet, fmt.Sprintf("%s/actions/runs/%d/artifacts?per_page=100", base, id))
	if err != nil {
		return result, err
	}
	if json.Unmarshal(raw, &result) != nil || result.Artifacts == nil || len(result.Artifacts) > 100 {
		return ciArtifactPage{}, errors.New("平台未提供有效的产物清单")
	}
	return result, nil
}
