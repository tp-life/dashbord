// 本机服务在用户主动建立项目关联时核对目标。既有服务独立运行，项目侧缺席不会停机或删除本机数据。
package localsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
)

const projectBindingV1 = "projects.local_binding.v1"

var (
	errBindingUnavailable = errors.New("暂时无法核对项目，请确认项目模块可用后重试")
	errBindingDenied      = errors.New("当前无权核对项目关联")
	errBindingMissing     = errors.New("项目不存在或已移入回收站，请重新选择")
	errServiceChanged     = errors.New("本机服务或项目关联已有变化，请刷新后重新编辑")
)

// checkProjectBinding 接收 ctx（请求上下文）、previous 和 next（string，原项目与新项目标识）。
// 返回不可用、无权或失效错误。只校验新增和实际更换的引用，允许保留悬空标识或主动解除。
// 核对在写事务外完成，不持有服务锁。两秒内未收到匹配的肯定响应时禁止本次新增关联，不自动重试。
func (m *Module) checkProjectBinding(ctx context.Context, previous, next string) error {
	next = strings.TrimSpace(next)
	if next == "" || previous == next {
		return nil
	}
	if m.projectBus == nil {
		return errBindingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := json.Marshal(map[string]string{"project_id": next})
	if err != nil {
		return errBindingUnavailable
	}
	result, err := m.projectBus.CallLocal(ctx, broker.BuiltinCaller(m.ID()), projectBindingV1, json.RawMessage(raw))
	if errors.Is(err, broker.ErrCapabilityDenied) {
		return errBindingDenied
	}
	data, ok := result.([]byte)
	var reply struct {
		ProjectID string `json:"project_id"`
		Available *bool  `json:"available"`
	}
	if err != nil || !ok || json.Unmarshal(data, &reply) != nil || reply.ProjectID != next || reply.Available == nil {
		return errBindingUnavailable
	}
	if !*reply.Available {
		return errBindingMissing
	}
	return nil
}

// writeBindingError 按 err（已脱敏的关联错误）向 w（http.ResponseWriter）写入状态，无返回值。
// 不向浏览器暴露消息体、数据库诊断或其他服务记录。
func writeBindingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errBindingDenied):
		writeErr(w, http.StatusForbidden, errBindingDenied)
	case errors.Is(err, errBindingMissing), errors.Is(err, errServiceChanged):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, ErrNotFound)
	default:
		writeErr(w, http.StatusServiceUnavailable, errBindingUnavailable)
	}
}
