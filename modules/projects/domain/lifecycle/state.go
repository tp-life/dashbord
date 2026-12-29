// Package lifecycle 定义项目计划对象的回收与恢复规则。状态跟随原对象，工作流状态和回收状态相互独立。
package lifecycle

import (
	"errors"
	"strings"
	"time"
)

// State 表示一次回收或恢复后的版本。空指针表示从未回收，恢复后保留版本与批次，旧设备不能借缺省值复活对象。
type State struct {
	Version    int        `json:"version"`
	Revision   int64      `json:"revision"`
	Batch      string     `json:"batch"`
	RecycledAt *time.Time `json:"recycled_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

// Retention 是进入清理预检前的保留期。达到该时间不会直接删除，也不禁止恢复尚未清理的记录。
const Retention = 30 * 24 * time.Hour

// 限制版本范围，保证浏览器可以无损比较服务端序号，同时防止递增溢出。
const maxRevision = 1<<53 - 1

var ErrChanged = errors.New("回收状态已变化，请刷新后重试")
var ErrInvalid = errors.New("无法识别回收版本或保留期限，请检查数据并升级客户端")

// Validate 无参数，返回协议或状态错误。奇数版本回收，偶数版本恢复，禁止不完整的保留期限。
func (s *State) Validate() error {
	if s == nil {
		return nil
	}
	if s.Version != 1 || s.Revision < 1 || s.Revision > maxRevision || strings.TrimSpace(s.Batch) == "" || len(s.Batch) > 128 {
		return ErrInvalid
	}
	if s.Revision%2 == 0 {
		if s.RecycledAt != nil || s.ExpiresAt != nil {
			return ErrInvalid
		}
		return nil
	}
	if s.RecycledAt == nil || s.ExpiresAt == nil || s.RecycledAt.IsZero() || !s.RecycledAt.Add(Retention).Equal(*s.ExpiresAt) {
		return ErrInvalid
	}
	return nil
}

// Recycle 接收 batch（string，业务操作标识）、now（time.Time，当前时间），返回新状态或重复回收、版本错误。
// 保留期按绝对时间计算，设备时区变化不影响清理资格。
func (s *State) Recycle(batch string, now time.Time) (*State, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	rev := int64(1)
	if s != nil {
		if s.RecycledAt != nil || s.Revision >= maxRevision-1 {
			return nil, ErrChanged
		}
		rev = s.Revision + 1
	}
	at := now.UTC().Truncate(time.Second)
	until := at.Add(Retention)
	next := &State{Version: 1, Revision: rev, Batch: batch, RecycledAt: &at, ExpiresAt: &until}
	return next, next.Validate()
}

// Restore 接收 batch（string，用户看到的回收批次），返回已恢复状态或无效、过期操作错误。
// 同一对象再次回收时使用新批次，迟到的恢复请求不能撤销后续操作。
func (s *State) Restore(batch string) (*State, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s == nil || s.RecycledAt == nil || s.Batch != batch || s.Revision >= maxRevision {
		return nil, ErrChanged
	}
	return &State{Version: 1, Revision: s.Revision + 1, Batch: batch}, nil
}

// Latest 接收同一实体两个已校验的状态 a、b，返回优先保留的状态，无错误。
// 先比较操作代数，同代离线回收以批次和回收时间稳定裁决，避免设备时钟偏差让旧操作覆盖恢复。
func Latest(a, b *State) *State {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.Revision != b.Revision {
		if a.Revision > b.Revision {
			return a
		}
		return b
	}
	if a.Batch != b.Batch {
		if a.Batch > b.Batch {
			return a
		}
		return b
	}
	if a.RecycledAt != nil && a.RecycledAt.After(*b.RecycledAt) {
		return a
	}
	return b
}
