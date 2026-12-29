// 素材只引用项目稳定标识。名称是临时展示数据，不能持久化、同步或放进备份。
package assets

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/tp-life/workbench/broker"
)

const projectNamesV1 = "projects.names.v1"

// resolveUsageProjects 按 ctx（context.Context）和 b（*broker.Broker）解析 ids（map[string]bool，素材集已引用的标识）。
// 返回稳定排序的关联项目。提供者缺失、停用、超时或响应无效时仅显示原标识，不修改本地引用，不向外传播可选查询错误。
func resolveUsageProjects(ctx context.Context, b *broker.Broker, ids map[string]bool) []AssetUsageProject {
	keys := make([]string, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	out := make([]AssetUsageProject, len(keys))
	for i, id := range keys {
		out[i] = AssetUsageProject{ID: id, Name: id}
	}
	if b == nil || len(keys) == 0 {
		return out
	}

	// 各批次共享一个截止时间，避免大集合按批次累计等待。总线失败后停止后续查询，不重试。
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for start := 0; start < len(keys) && ctx.Err() == nil; start += 256 {
		end := min(start+256, len(keys))
		raw, err := json.Marshal(map[string][]string{"ids": keys[start:end]})
		if err != nil {
			break
		}
		result, err := b.CallLocal(ctx, broker.BuiltinCaller("assets"), projectNamesV1, json.RawMessage(raw))
		if err != nil {
			break
		}
		var reply struct {
			Names map[string]string `json:"names"`
		}
		data, ok := result.([]byte)
		if !ok || json.Unmarshal(data, &reply) != nil || reply.Names == nil {
			break
		}
		// 逐一回填本批请求的标识，忽略意外多出的名称和其他批次的结果。
		for i := start; i < end; i++ {
			if name := reply.Names[keys[i]]; name != "" {
				out[i].Name = name
			}
		}
	}
	// 比较器按索引 i、j（int）返回排序先后，无错误。同名项目保持标识次序。
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
