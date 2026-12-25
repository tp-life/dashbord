// Package contract is the practice (学习) module's public protocol: capability IDs with their
// request and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the practice module's ID.
const ModuleID = "practice"

// Capabilities provided by practice.
var (
	// DueSummaryV1 tells a daily planner what is due in practice on At's day: today's unsolved
	// picks, then problems due for review (at most 5), and the number of cards left for the day.
	DueSummaryV1 = broker.Cap[DueSummaryReq, DueSummary]("practice.due_summary.v1")

	// ResolveProblemsV1 looks up problems by exact slug and extracts problem references mentioned
	// in free-form texts (e.g. daily plan items or todos), returning normalized metadata and
	// today's completion status.
	ResolveProblemsV1 = broker.Cap[ResolveProblemsReq, ResolveProblemsRes]("practice.resolve_problems.v1")
)

// DueSummaryReq is DueSummaryV1's request; a zero At means now.
type DueSummaryReq struct {
	At time.Time `json:"at,omitzero"`
}

// DueSummary is DueSummaryV1's response.
type DueSummary struct {
	CardsDue int          `json:"cards_due"`
	Problems []ProblemRef `json:"problems"`
}

// ProblemRef is one problem in a DueSummary.
type ProblemRef struct {
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty"`
}

// ProblemLookupItem is one text snippet to scan for problem mentions in ResolveProblemsV1.
type ProblemLookupItem struct {
	Text   string `json:"text"`
	Strict bool   `json:"strict,omitempty"`
}

// ResolveProblemsReq is ResolveProblemsV1's request; a zero At means now.
type ResolveProblemsReq struct {
	At    time.Time           `json:"at,omitzero"`
	Slugs []string            `json:"slugs,omitempty"`
	Items []ProblemLookupItem `json:"items,omitempty"`
}

// ProblemMatch is one resolved problem returned by ResolveProblemsV1.
type ProblemMatch struct {
	Slug       string `json:"slug"`
	FrontendID string `json:"frontend_id,omitempty"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty,omitempty"`
	DoneToday  bool   `json:"done_today,omitempty"`
}

// ResolveProblemsRes is ResolveProblemsV1's response.
type ResolveProblemsRes struct {
	BySlug  map[string]ProblemMatch `json:"by_slug,omitempty"`
	Matched [][]ProblemMatch        `json:"matched,omitempty"`
}
