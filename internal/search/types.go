// Package search provides the unified cross-module search engine (GET /api/search and Broker
// capability workbench.search.v1) covering all 18 flagship modules for ⌘K, F1 MCP and F5 Copilot.
package search

import (
	"context"
	"strings"
	"time"
)

// EntityRef uniquely identifies any business entity across Dashbord modules.
type EntityRef struct {
	Module string `json:"module"`
	Type   string `json:"type"`
	ID     string `json:"id"`
}

// UiLink matches @workbench/shell's UiLink navigation target.
type UiLink struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}

// SearchQuery is the parsed search input passed to each module Provider.
type SearchQuery struct {
	Raw     string
	Term    string
	Modules []string // empty means all enabled modules
	Tags    []string
	Limit   int
	ForAI   bool // when true (MCP / Copilot), excludes ai_exclude notes
}

// SearchHit is a single normalized search result across any module.
type SearchHit struct {
	Entity    EntityRef `json:"entity"`
	Category  string    `json:"category"`
	Title     string    `json:"title"`
	Subtitle  string    `json:"subtitle,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Score     float64   `json:"score"`
	UpdatedAt string    `json:"updated_at,omitempty"`
	Locked    bool      `json:"locked,omitempty"`
	Link      UiLink    `json:"link"`
}

// SearchResponse 区分读取失败、独立超时和正常无命中，错误仅包含来源标识。
type SearchResponse struct {
	Query           string      `json:"query"`
	Term            string      `json:"term"`
	Modules         []string    `json:"modules,omitempty"`
	Tags            []string    `json:"tags,omitempty"`
	Hits            []SearchHit `json:"hits"`
	FailedModules   []string    `json:"failed_modules,omitempty"`
	TimedOutModules []string    `json:"timed_out_modules,omitempty"`
}

// CapabilityReq is the input payload for workbench.search.v1.
type CapabilityReq struct {
	Query   string   `json:"query" jsonschema:"description=Search query; supports @module prefixes (e.g. @note, @proj, @book, @gh, @warn) and #tag filters"`
	Modules []string `json:"modules,omitempty" jsonschema:"description=Optional list of module IDs to restrict search to"`
	Tags    []string `json:"tags,omitempty" jsonschema:"description=Optional list of tags to filter by"`
	Limit   int      `json:"limit,omitempty" jsonschema:"description=Maximum total hits to return (default 20, max 50)"`
}

// Provider is implemented by each searchable module adapter.
type Provider interface {
	ModuleID() string
	Aliases() []string
	Search(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

var aliasToModule = map[string]string{
	"note":     "notes",
	"notes":    "notes",
	"proj":     "projects",
	"project":  "projects",
	"projects": "projects",
	"cal":      "schedule",
	"todo":     "schedule",
	"todos":    "schedule",
	"sched":    "schedule",
	"schedule": "schedule",
	"rss":      "rss",
	"read":     "rss",
	"book":     "books",
	"books":    "books",
	"col":      "collect",
	"collect":  "collect",
	"asset":    "assets",
	"assets":   "assets",
	"code":     "codelab",
	"codelab":  "codelab",
	"card":     "practice",
	"prac":     "practice",
	"practice": "practice",
	"gh":       "github",
	"github":   "github",
	"mkt":      "market",
	"market":   "market",
	"hot":      "hot",
	"warn":     "warnings",
	"warning":  "warnings",
	"warnings": "warnings",
	"dep":      "deploy",
	"deploy":   "deploy",
	"frp":      "frp",
	"dev":      "devtools",
	"devtools": "devtools",
	"svc":      "local",
	"local":    "local",
	"net":      "network",
	"network":  "network",
}

// ParseQuery parses "@module" and "#tag" tokens out of a raw user search string.
func ParseQuery(raw string, extraModules []string, extraTags []string, limit int) SearchQuery {
	q := SearchQuery{Raw: strings.TrimSpace(raw), Limit: limit}
	modSet := map[string]bool{}
	tagSet := map[string]bool{}
	addMod := func(m string) {
		m = strings.ToLower(strings.TrimSpace(m))
		if mapped, ok := aliasToModule[m]; ok {
			m = mapped
		}
		if m != "" && !modSet[m] {
			modSet[m] = true
			q.Modules = append(q.Modules, m)
		}
	}
	addTag := func(t string) {
		t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
		low := strings.ToLower(t)
		if t != "" && !tagSet[low] {
			tagSet[low] = true
			q.Tags = append(q.Tags, t)
		}
	}
	for _, m := range extraModules {
		addMod(m)
	}
	for _, t := range extraTags {
		addTag(t)
	}

	var terms []string
	for _, tok := range strings.Fields(q.Raw) {
		if strings.HasPrefix(tok, "@") && len(tok) > 1 {
			key := strings.ToLower(strings.TrimPrefix(tok, "@"))
			if mod, ok := aliasToModule[key]; ok {
				addMod(mod)
				continue
			}
		}
		if strings.HasPrefix(tok, "#") && len(tok) > 1 {
			addTag(tok)
			continue
		}
		terms = append(terms, tok)
	}
	q.Term = strings.Join(terms, " ")
	if q.Limit <= 0 {
		q.Limit = 40
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	return q
}

// scoreText computes a normalized 0..100 relevance score for a candidate title and subtitle.
func scoreText(term, title, subtitle string) float64 {
	t := strings.ToLower(strings.TrimSpace(term))
	if t == "" {
		return 50
	}
	lt := strings.ToLower(title)
	if lt == t {
		return 100
	}
	if strings.HasPrefix(lt, t) {
		return 88
	}
	if strings.Contains(lt, t) {
		return 76
	}
	if strings.Contains(strings.ToLower(subtitle), t) {
		return 60
	}
	return 45
}

func fmtISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func truncate(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
