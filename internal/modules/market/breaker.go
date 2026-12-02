package market

import (
	"errors"
	"net/url"
	"sync"
	"time"
)

// errCircuitOpen is returned immediately when a host is cooling down after consecutive failures.
var errCircuitOpen = errors.New("数据源暂时熔断")

// hostBreaker tracks consecutive failures per upstream host so a broken endpoint (such as
// Eastmoney's push2 cluster returning 502s) is skipped immediately instead of stalling every
// request behind retries and timeouts.
type hostBreaker struct {
	mu       sync.Mutex
	hosts    map[string]*hostState
	thresh   int
	cooldown time.Duration
	now      func() time.Time
}

type hostState struct {
	fails     int
	openUntil time.Time
}

func newHostBreaker(threshold int, cooldown time.Duration) *hostBreaker {
	return &hostBreaker{
		hosts:    map[string]*hostState{},
		thresh:   threshold,
		cooldown: cooldown,
		now:      time.Now,
	}
}

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// allow reports whether requests to host should proceed.
func (b *hostBreaker) allow(host string) bool {
	if b == nil || host == "" {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[host]
	if !ok || st.openUntil.IsZero() {
		return true
	}
	if b.now().After(st.openUntil) {
		// Half-open: let one probe through; if it fails, recordFail re-opens immediately.
		st.openUntil = time.Time{}
		st.fails = b.thresh - 1
		return true
	}
	return false
}

func (b *hostBreaker) recordOK(host string) {
	if b == nil || host == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.hosts[host]; ok {
		st.fails = 0
		st.openUntil = time.Time{}
	}
}

func (b *hostBreaker) recordFail(host string) {
	if b == nil || host == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.hosts[host]
	if !ok {
		st = &hostState{}
		b.hosts[host] = st
	}
	st.fails++
	if st.fails >= b.thresh {
		st.openUntil = b.now().Add(b.cooldown)
	}
}
