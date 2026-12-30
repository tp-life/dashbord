// 不同设备操作必须使用独立的确认表。即使摘要重复，外发授权也不能打开终端。
package projects

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// actionApproval 是一次短期授权。仅在当前进程保留摘要、撤销范围和期限，重启即失效，不进入同步、备份或日志。
type actionApproval struct {
	fingerprint [32]byte
	// 需要先重读来源再复核正文的操作额外绑定取材范围。普通操作使用零值，沿用原有单步确认。
	binding    [32]byte
	project    string
	generation uint64
	expires    time.Time
}

// actionApprovals 的互斥锁仅保护确认表。文件读取、外部调用和写响应均在锁外进行。
type actionApprovals struct {
	mu      sync.Mutex
	pending map[string]actionApproval
}

// check 用 token（string，预览为空）、digest（请求摘要）和 now（校验时间）签发或消费确认。
// 返回有效票据或空串，无异常。检查和删除在同一临界区，双击与重放最多允许一次操作。
func (a *actionApprovals) check(token string, digest [32]byte, now time.Time) string {
	if token == "" {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.issueLocked(actionApproval{fingerprint: digest}, now)
	}
	v, ok := a.claim(token, [32]byte{}, now)
	if !ok || v.fingerprint != digest {
		return ""
	}
	return token
}

// claim 接收 token（确认标识）、binding（取材前可验证的范围摘要）和 now（当前时间）。
// 返回该次确认及领取是否成功，无异常。先原子取走再读取外部资料，范围不符、读失败和取消均不退回，重试必须重新预览。
func (a *actionApprovals) claim(token string, binding [32]byte, now time.Time) (actionApproval, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.pending[token]
	delete(a.pending, token)
	if !ok || !now.Before(v.expires) || v.binding != binding {
		return actionApproval{}, false
	}
	return v, true
}

// issueLocked 接收 entry（摘要与可选的撤销范围）和 now（签发时刻）。返回一次性确认标识，容量不足时返回空串。
// 调用方必须持有确认表互斥锁，使清理、计数和签发不可分割。表内没有任何被预览的正文。
func (a *actionApprovals) issueLocked(entry actionApproval, now time.Time) string {
	if a.pending == nil {
		a.pending = make(map[string]actionApproval)
	}
	for key, v := range a.pending {
		if !now.Before(v.expires) {
			delete(a.pending, key)
		}
	}
	if len(a.pending) >= 128 {
		return ""
	}
	token := uuid.NewString()
	entry.expires = now.Add(5 * time.Minute)
	a.pending[token] = entry
	return token
}
