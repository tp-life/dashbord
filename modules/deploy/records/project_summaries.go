// 部署侧独立声明 projects.deployment.v1 的列表消息。项目展示字段随请求生效，不作为发布授权和同步数据。
package records

import (
	"context"
	"errors"
	"slices"

	"github.com/tp-life/workbench/broker"
)

// summaryReply 只解析展示字段。提供方即使返回额外配置也不会进入实例列表的项目缓存。
type summaryReply struct {
	Projects []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Slug    string `json:"slug"`
		Service string `json:"service_type"`
	} `json:"projects"`
}

// Summaries 接收 ids（部署列表已去重的项目标识），返回展示投影或授权、超时及协议错误。
// 所有分片共享一次截止时间，任何分片失败都丢弃未完成的结果，不通过单项配置绕过权限。
func (r ProjectReader) Summaries(ids []string) (map[string]*Project, error) {
	ctx, cancel := context.WithTimeout(context.Background(), broker.DefaultTimeout)
	defer cancel()
	out := make(map[string]*Project, len(ids))
	for chunk := range slices.Chunk(ids, 500) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var reply summaryReply
		if err := r.call(ctx, map[string]any{"op": "summaries", "ids": chunk}, &reply); err != nil {
			return nil, err
		}
		if reply.Projects == nil || len(reply.Projects) > len(chunk) {
			return nil, errors.New("项目摘要响应格式异常")
		}
		// 返回顺序由提供方决定，禁止按数组位置关联。未返回的标识表示当前不可用，额外标识及重复标识拒收。
		requested := make(map[string]bool, len(chunk))
		for _, id := range chunk {
			requested[id] = true
		}
		for _, p := range reply.Projects {
			if !requested[p.ID] || out[p.ID] != nil {
				return nil, errors.New("项目摘要标识不匹配")
			}
			out[p.ID] = &Project{ID: p.ID, Name: p.Name, Slug: p.Slug, ServiceType: p.Service}
		}
	}
	return out, nil
}
