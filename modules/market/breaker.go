package market

import (
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// errCircuitOpen is returned immediately when a host is cooling down after consecutive failures.
var errCircuitOpen = httpx.ErrCircuitOpen

// hostBreaker wraps the shared httpx.HostBreaker for market data sources.
type hostBreaker struct {
	b   *httpx.HostBreaker
	now func() time.Time
}

func newHostBreaker(threshold int, cooldown time.Duration) *hostBreaker {
	h := &hostBreaker{b: httpx.NewHostBreaker(threshold, cooldown), now: time.Now}
	h.b.SetClock(func() time.Time { return h.now() })
	return h
}

func hostOf(rawURL string) string { return httpx.HostOf(rawURL) }

func (h *hostBreaker) allow(host string) bool {
	if h == nil {
		return true
	}
	return h.b.Allow(host)
}

func (h *hostBreaker) recordOK(host string) {
	if h != nil {
		h.b.RecordOK(host)
	}
}

func (h *hostBreaker) recordFail(host string) {
	if h != nil {
		h.b.RecordFail(host)
	}
}

func (h *hostBreaker) resetAll() {
	if h != nil {
		h.b.ResetAll()
	}
}
