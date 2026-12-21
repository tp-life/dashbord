package httpx

import (
	"time"

	wbhttpx "github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// ErrCircuitOpen, BreakerStatus, and HostBreaker are aliased from pkg/workbench/httpx so
// flagship and standalone Workbench modules share one canonical HTTP circuit breaker.
var ErrCircuitOpen = wbhttpx.ErrCircuitOpen

type (
	BreakerStatus = wbhttpx.BreakerStatus
	HostBreaker   = wbhttpx.HostBreaker
)

func NewHostBreaker(threshold int, cooldown time.Duration) *HostBreaker {
	return wbhttpx.NewHostBreaker(threshold, cooldown)
}

func HostOf(rawURL string) string {
	return wbhttpx.HostOf(rawURL)
}
