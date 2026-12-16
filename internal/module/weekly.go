package module

import (
	"context"
	"time"
)

// WeeklyMetric is one quantitative KPI compared between this week and last week.
type WeeklyMetric struct {
	Label    string `json:"label"`
	Current  int    `json:"current"`
	Previous int    `json:"previous"`
	Unit     string `json:"unit,omitempty"`
	// NoPrevious marks metrics without data for the previous week, so no comparison is shown.
	NoPrevious bool `json:"no_previous,omitempty"`
}

// WeeklyListItem is one highlight row (e.g. hardest flashcard, top hot topic, longest warning streak).
type WeeklyListItem struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

// WeeklySection is one module's structured contribution to the Weekly Review.
type WeeklySection struct {
	Module    string                      `json:"module"`
	Title     string                      `json:"title"`
	LocalOnly bool                        `json:"local_only,omitempty"`
	Error     string                      `json:"error,omitempty"`
	Metrics   []WeeklyMetric              `json:"metrics"`
	Lists     map[string][]WeeklyListItem `json:"lists,omitempty"`
}

// WeeklyReporter is optionally implemented by modules that contribute metrics to the weekly review.
type WeeklyReporter interface {
	WeeklyStats(ctx context.Context, from, to time.Time) (WeeklySection, error)
}
