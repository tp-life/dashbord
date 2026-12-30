// 交付目标以选中的实例标识及其配置版本为准。确认只在本次请求内有效，不构成离线执行授权。
package delivery

import (
	"errors"
	"strings"
	"time"
)

// TargetVersions 保存一次交付所见的实例配置版本，不包含机器地址、凭据或运行状态。
type TargetVersions map[string]time.Time

// ErrTargetChanged 表示选择集或配置发生变化，调用方必须让用户重新核实，不能自动接受新版本。
var ErrTargetChanged = errors.New("部署目标或配置已变化，请刷新并重新核对所选实例")

// Validate 接收 ids（[]string，用户选中目标），返回空目标、重复、缺项或额外版本错误。
// 旧客户端没有版本清单时允许由服务端首次授权时建立，传入清单后必须完整覆盖，不能部分回退到旧模式。
func (v TargetVersions) Validate(ids []string) error {
	if len(ids) == 0 || v != nil && len(v) != len(ids) {
		return ErrTargetChanged
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || seen[id] || v != nil && v[id].IsZero() {
			return ErrTargetChanged
		}
		seen[id] = true
	}
	return nil
}

// Check 接收 id（string，实例标识）与 current（time.Time，实际配置版本）。
// 返回目标变化错误。时间按同一瞬间比较，避免时区表示差异造成误判。
func (v TargetVersions) Check(id string, current time.Time) error {
	if v != nil && (v[id].IsZero() || !v[id].Equal(current)) {
		return ErrTargetChanged
	}
	return nil
}
