package devtools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// RegisterCapabilities publishes devtools' API collection and request catalog capability
// (`devtools.collections.v1`) while strictly stripping encrypted authentication secrets.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.Provide(
		"devtools",
		module.CapabilitySpec{
			ID:              "devtools.collections.v1",
			Title:           "查询接口调试集合与请求定义目录",
			Description:     "读取已保存的 HTTP/SSE/WebSocket 调试集合与请求元数据（严格脱敏剔除 Auth Secret 与密文环境变量）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取接口调试集合与请求结构（不含密钥）",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				CollectionID    string `json:"collection_id,omitempty"`
				IncludeRequests bool   `json:"include_requests,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			cols, err := m.Store.ListDevtoolsCollections(false)
			if err != nil {
				return nil, err
			}
			colFilter := strings.TrimSpace(req.CollectionID)
			cleanCols := make([]DevtoolsCollection, 0, len(cols))
			for _, c := range cols {
				if colFilter != "" && c.ID != colFilter {
					continue
				}
				c.Auth.Secret = ""
				cleanCols = append(cleanCols, c)
			}
			res := map[string]any{"collections": cleanCols}
			if req.IncludeRequests || colFilter != "" {
				reqs, rerr := m.Store.ListDevtoolsRequests(colFilter)
				if rerr != nil {
					return nil, rerr
				}
				for i := range reqs {
					reqs[i].Auth.Secret = ""
				}
				res["requests"] = reqs
			}
			return res, nil
		},
	)
}
