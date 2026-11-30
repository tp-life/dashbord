package module

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Tone is a semantic status colour shared by summaries, metrics and alerts.
type Tone string

const (
	ToneOK      Tone = "ok"
	ToneWarn    Tone = "warn"
	ToneError   Tone = "error"
	ToneInfo    Tone = "info"
	ToneMuted   Tone = "muted"
	ToneUnknown Tone = "unknown"
)

// Metric is one key figure shown on a workbench card.
type Metric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value string `json:"value"`
	Unit  string `json:"unit,omitempty"`
	Tone  Tone   `json:"tone,omitempty"`
}

// Link points at a place in the web UI: #<module>/<tab>, with an optional entity reference.
type Link struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// Alert is something on a module that needs attention.
type Alert struct {
	// ID is stable across refreshes (e.g. "deploy.dep.<id>.stopped") so the UI can de-duplicate.
	ID       string `json:"id"`
	Severity Tone   `json:"severity"` // warn | error
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Link     *Link  `json:"link,omitempty"`
}

// MaxMetrics is the number of metrics a workbench card shows.
const MaxMetrics = 4

// Summary is a module's at-a-glance state for the workbench home page.
type Summary struct {
	ModuleID  string    `json:"module_id"`
	Title     string    `json:"title"`
	Kind      string    `json:"kind"`
	State     Tone      `json:"state"`
	Headline  string    `json:"headline,omitempty"`
	Metrics   []Metric  `json:"metrics"`
	Alerts    []Alert   `json:"alerts"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Summarizer is optionally implemented by modules (and connector integrations) that provide a
// workbench summary. Implementations should be cheap: the workbench calls every summarizer
// concurrently with a short timeout and caches the result for a few seconds.
type Summarizer interface {
	Summary(ctx context.Context) (Summary, error)
}

// StateFromAlerts returns the worst alert severity, or ok when there are none.
func StateFromAlerts(alerts []Alert) Tone {
	state := ToneOK
	for _, a := range alerts {
		switch a.Severity {
		case ToneError:
			return ToneError
		case ToneWarn:
			state = ToneWarn
		}
	}
	return state
}

// Collect calls s.Summary bounded by timeout, even if the implementation ignores its context,
// and converts a panic into an error so one module can never break the workbench.
func Collect(ctx context.Context, timeout time.Duration, s Summarizer) (Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type result struct {
		sum Summary
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("获取摘要异常: %v", r)}
			}
		}()
		sum, err := s.Summary(ctx)
		ch <- result{sum, err}
	}()
	select {
	case r := <-ch:
		return r.sum, r.err
	case <-ctx.Done():
		return Summary{}, errors.New("获取摘要超时")
	}
}
