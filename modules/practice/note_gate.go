// 学习写入笔记的单次授权。报告和停点共用许可规则，签发时用不同用途的来源标识隔离。
package practice

import (
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

// notePermission 绑定本次预览、调用身份和截止时间。只驻留本机进程内，服务重启后不能复用或恢复。
type notePermission struct {
	owner, id string
	digest    [32]byte
	expires   time.Time
}

// noteGate 串行管理单次笔记许可，不跨设备同步，只保留正文摘要。
type noteGate struct {
	mu      sync.Mutex
	entries map[string]notePermission
}

// token 接收可选票据、身份、用途与来源版本及即将发送的 Markdown。空票据签发五分钟预览，其他情况原子消费，返回票据和错误。
// 发送前即消费，未知回执不能重复创建笔记。清理和插入共享短锁，外部请求不得持锁。
func (g *noteGate) token(ticket, owner, id, body string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if owner == "" {
		return "", errors.New("无法确认当前面板身份")
	}
	if g.entries == nil {
		g.entries = map[string]notePermission{}
	}
	now := time.Now()
	for k, v := range g.entries {
		if !now.Before(v.expires) {
			delete(g.entries, k)
		}
	}
	digest := sha256.Sum256([]byte(body))
	if ticket == "" {
		if len(g.entries) >= 128 {
			return "", errors.New("等待确认的笔记较多，请稍后重试")
		}
		idToken := uuid.NewString()
		g.entries[idToken] = notePermission{owner, id, digest, now.Add(5 * time.Minute)}
		return idToken, nil
	}
	v, ok := g.entries[ticket]
	if !ok || v.owner != owner || v.id != id || v.digest != digest {
		return "", errors.New("笔记许可失效，请重新核对笔记内容")
	}
	delete(g.entries, ticket)
	return ticket, nil
}
