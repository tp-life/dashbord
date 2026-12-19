package module

import (
	"context"
	"time"

	wbmodule "github.com/tp-life/dashbord/pkg/workbench/module"
)

const (
	ToneOK      = wbmodule.ToneOK
	ToneWarn    = wbmodule.ToneWarn
	ToneError   = wbmodule.ToneError
	ToneInfo    = wbmodule.ToneInfo
	ToneMuted   = wbmodule.ToneMuted
	ToneUnknown = wbmodule.ToneUnknown

	MaxMetrics = wbmodule.MaxMetrics
)

type (
	Tone       = wbmodule.Tone
	Metric     = wbmodule.Metric
	Link       = wbmodule.Link
	Alert      = wbmodule.Alert
	Summary    = wbmodule.Summary
	Summarizer = wbmodule.Summarizer
)

func StateFromAlerts(alerts []Alert) Tone {
	return wbmodule.StateFromAlerts(alerts)
}

func Collect(ctx context.Context, timeout time.Duration, s Summarizer) (Summary, error) {
	return wbmodule.Collect(ctx, timeout, s)
}
