// 部署实例关联查询只在本模块内解析弱引用。结果为请求级投影，不写入同步、备份或磁盘缓存。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// referenceLookupV1 的调用方只持有标识，不得通过查询获取正文、配置或凭据。
const referenceLookupV1 = "deploy.references.v1"

// lookupReferences 接收 ctx（context.Context）、caller（broker.Caller）和 arg（any，须为含查询类型和标识的 json.RawMessage）。
// 返回部署实例摘要数组或鉴权、参数、存储错误。只认可总线认证的内置索引，不能用请求体伪造身份。
func (s *Server) lookupReferences(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "refs" {
		return nil, broker.ErrCapabilityDenied
	}
	var query struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, &query) != nil || strings.TrimSpace(query.ID) == "" {
		return nil, errors.New("无效的关联目标")
	}
	if s.Store == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	return s.Store.DeploymentReferences(ctx, query.Kind, query.ID)
}
