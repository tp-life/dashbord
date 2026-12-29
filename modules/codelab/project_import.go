// 源码阅读只在选择本机项目时临时解析目录，绑定信息保存在本机表，不随仓库元数据上传。
package codelab

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
)

const projectCheckoutsV1 = "projects.local_refs.v1"

// localProjects 接收 ctx（context.Context）和 id（string，空串列出可导入选项），返回本机项目或权限、总线与消息错误。
// 先判断本机文件访问权限。读请求最多等待三秒，跟随 HTTP 取消，超时后不自动重试。
func (m *Module) localProjects(ctx context.Context, id string) ([]ProjectRef, error) {
	if !m.localAllowed() {
		return nil, broker.ErrCapabilityDenied
	}
	if m.Broker == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	if strings.TrimSpace(id) != id {
		return nil, errors.New("项目标识无效")
	}
	raw, err := json.Marshal(map[string]any{"id": id, "choices_only": id == ""})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), projectCheckoutsV1, json.RawMessage(raw))
	if err != nil {
		return nil, err
	}
	data, ok := result.([]byte)
	var reply struct {
		Projects []ProjectRef `json:"projects"`
	}
	if !ok || json.Unmarshal(data, &reply) != nil || reply.Projects == nil {
		return nil, errors.New("无法识别项目目录响应")
	}
	// 不能把列表首项当作所选目录。查询失效返回空列表，重复或串项一律中止，避免读取其他项目。
	if id != "" && len(reply.Projects) > 0 && (len(reply.Projects) != 1 || reply.Projects[0].ID != id) {
		return nil, errors.New("项目目录响应与所选项目不一致")
	}
	return reply.Projects, nil
}

// checkoutOrigin 接收 dir（string，本机检出目录），返回可保存的远端来源或空串，不回显原始错误。
// Git 可能通过地址替换注入密钥。读取结果只接受源码阅读支持的网络协议，丢弃 HTTP 认证、密码和签名参数。
func checkoutOrigin(dir string) string {
	raw := gitOriginURL(dir)
	if validateGitRemoteURL(raw) != nil {
		return ""
	}
	if gitSCPURLRe.MatchString(raw) {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	if u.Scheme == "ssh" && u.User != nil {
		u.User = url.User(u.User.Username())
	} else {
		u.User = nil
	}
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
	return u.String()
}
