package rss

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// RSSRule handles new articles as they arrive: mark them read (mute) or put them in 稍后查看.
//
// Sync: module "rss", entity "rule", entity ID = the rule's UUID. A feed scope is the feed's natural
// key (kind + url), a weak reference: the feed may be missing on a device.
type RSSRule struct {
	ID        string    `json:"id"`
	Enabled   bool      `json:"enabled"`
	Scope     string    `json:"scope"` // all | folder | feed
	Folder    string    `json:"folder"`
	FeedKind  string    `json:"feed_kind"`
	FeedURL   string    `json:"feed_url"`
	Field     string    `json:"field"` // title | author | content | any
	Match     string    `json:"match"` // contains | regex
	Pattern   string    `json:"pattern"`
	Action    string    `json:"action"` // read | later
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	RuleActionRead   = "read"
	RuleActionLater  = "later"
	RuleActionNotify = "notify"
	maxRSSRules      = 200
)

func normalizeRSSRule(r *RSSRule) error {
	r.Scope = pick(r.Scope, []string{"all", "folder", "feed"})
	r.Field = pick(r.Field, []string{"title", "author", "content", "any"})
	r.Match = pick(r.Match, []string{"contains", "regex"})
	r.Action = pick(r.Action, []string{RuleActionRead, RuleActionLater, RuleActionNotify})
	r.Pattern = strings.TrimSpace(r.Pattern)
	if r.Scope != "folder" {
		r.Folder = ""
	}
	if r.Scope != "feed" {
		r.FeedKind, r.FeedURL = "", ""
	}
	r.CreatedAt = r.CreatedAt.UTC().Truncate(time.Second)
	r.UpdatedAt = r.UpdatedAt.UTC().Truncate(time.Second)
	switch {
	case r.Pattern == "":
		return RSSInputError{"请填写要匹配的文字"}
	case len([]rune(r.Pattern)) > 500:
		return RSSInputError{"匹配内容过长"}
	case r.Scope == "folder" && r.Folder == "":
		return RSSInputError{"请选择分组"}
	case r.Scope == "feed" && r.FeedURL == "":
		return RSSInputError{"请选择订阅"}
	}
	if r.Match == "regex" {
		if _, err := regexp.Compile("(?i)" + r.Pattern); err != nil {
			return RSSInputError{"正则表达式有误：" + err.Error()}
		}
	}
	return nil
}

// RSSRuleMatcher tests articles against one rule.
type RSSRuleMatcher struct {
	Rule RSSRule
	re   *regexp.Regexp
}

// CompileRSSRule validates a rule and prepares it for matching.
func CompileRSSRule(r RSSRule) (*RSSRuleMatcher, error) {
	if err := normalizeRSSRule(&r); err != nil {
		return nil, err
	}
	m := &RSSRuleMatcher{Rule: r}
	p := r.Pattern
	if r.Match == "contains" {
		p = regexp.QuoteMeta(p)
	}
	var err error
	m.re, err = regexp.Compile("(?i)" + p)
	return m, err
}

// InScope reports whether the rule covers a feed.
func (m *RSSRuleMatcher) InScope(f *RSSFeed) bool {
	switch m.Rule.Scope {
	case "folder":
		return f.Folder == m.Rule.Folder
	case "feed":
		return f.Kind == m.Rule.FeedKind && f.URL == m.Rule.FeedURL
	}
	return true
}

// Matches tests an article; content returns its plain text and is only called when needed.
func (m *RSSRuleMatcher) Matches(a *RSSArticle, content func() string) bool {
	field := m.Rule.Field
	if (field == "title" || field == "any") && (m.re.MatchString(a.Title) || (a.TitleZh != "" && m.re.MatchString(a.TitleZh))) {
		return true
	}
	if (field == "author" || field == "any") && a.Author != "" && m.re.MatchString(a.Author) {
		return true
	}
	if field == "content" || field == "any" {
		return m.re.MatchString(a.Summary) || m.re.MatchString(content())
	}
	return false
}

const rssRuleCols = `id, enabled, scope, folder, feed_kind, feed_url, field, match, pattern, action, created_at, updated_at`

func scanRSSRule(r rowScanner) (RSSRule, error) {
	var x RSSRule
	err := r.Scan(&x.ID, &x.Enabled, &x.Scope, &x.Folder, &x.FeedKind, &x.FeedURL, &x.Field, &x.Match, &x.Pattern, &x.Action, &x.CreatedAt, &x.UpdatedAt)
	x.CreatedAt, x.UpdatedAt = x.CreatedAt.UTC(), x.UpdatedAt.UTC()
	return x, err
}

func (s *Store) writeRSSRule(r RSSRule) error {
	_, err := s.db().Exec(`INSERT OR REPLACE INTO rss_rules (`+rssRuleCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Enabled, r.Scope, r.Folder, r.FeedKind, r.FeedURL, r.Field, r.Match, r.Pattern, r.Action, r.CreatedAt, r.UpdatedAt)
	return err
}

// ListRSSRules returns every rule, oldest first.
func (s *Store) ListRSSRules() ([]RSSRule, error) {
	rows, err := s.db().Query(`SELECT ` + rssRuleCols + ` FROM rss_rules ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RSSRule{}
	for rows.Next() {
		r, err := scanRSSRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRSSRule returns one rule.
func (s *Store) GetRSSRule(id string) (*RSSRule, error) {
	r, err := scanRSSRule(s.db().QueryRow(`SELECT `+rssRuleCols+` FROM rss_rules WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// SaveRSSRule creates a rule (empty ID) or replaces an existing one.
func (s *Store) SaveRSSRule(r RSSRule) (*RSSRule, error) {
	now := time.Now()
	if r.ID == "" {
		var n int
		if err := s.db().QueryRow(`SELECT COUNT(*) FROM rss_rules`).Scan(&n); err != nil {
			return nil, err
		}
		if n >= maxRSSRules {
			return nil, RSSInputError{"规则太多了"}
		}
		r.ID, r.CreatedAt = uuid.NewString(), now
	} else {
		cur, err := s.GetRSSRule(r.ID)
		if err != nil {
			return nil, err
		}
		r.CreatedAt = cur.CreatedAt
	}
	r.UpdatedAt = now
	if err := normalizeRSSRule(&r); err != nil {
		return nil, err
	}
	if err := s.writeRSSRule(r); err != nil {
		return nil, err
	}
	s.recordSyncChange("rule", r.ID, false)
	return &r, nil
}

// DeleteRSSRule removes a rule.
func (s *Store) DeleteRSSRule(id string) error {
	if _, err := s.GetRSSRule(id); err != nil {
		return err
	}
	if err := s.SyncDeleteRSSRule(id); err != nil {
		return err
	}
	s.recordSyncChange("rule", id, true)
	return nil
}

// renameRuleFolder keeps folder rules pointing at a renamed folder. Removing a folder leaves the
// rule alone: it matches nothing until the user changes it.
func (s *Store) renameRuleFolder(from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	rules, err := s.ListRSSRules()
	if err != nil {
		return
	}
	for _, r := range rules {
		if r.Scope == "folder" && r.Folder == from {
			r.Folder = to
			_, _ = s.SaveRSSRule(r)
		}
	}
}

// ApplyRSSRuleAction applies a rule to a new article unless its state already came from another
// device. 稍后查看 takes the article's own time, so every device that runs the rule agrees.
func (s *Store) ApplyRSSRuleAction(a *RSSArticle, f *RSSFeed, read, later bool) (bool, error) {
	syncID := RSSArticleSyncID(f.Kind, f.URL, a.GUID)
	if st, _ := s.wb.GetSyncState(SyncModRSS, "article_state", syncID); st != nil {
		return false, nil
	}
	at := a.SortAt
	if a.PublishedAt != nil {
		at = *a.PublishedAt
	}
	var laterAt any
	if later {
		laterAt = at.UTC().Truncate(time.Second)
	}
	res, err := s.db().Exec(`UPDATE rss_articles SET read=?, later=?, later_at=? WHERE id=? AND read=0 AND later=0`, read, later, laterAt, a.ID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	s.recordSyncChange("article_state", syncID, false)
	return true, nil
}

// ---------------------------------------------------------------- sync (never emits to the outbox)

// RSSRuleSync is the portable payload: the rule without its ID.
type RSSRuleSync struct {
	Enabled   bool      `json:"enabled"`
	Scope     string    `json:"scope"`
	Folder    string    `json:"folder"`
	FeedKind  string    `json:"feed_kind"`
	FeedURL   string    `json:"feed_url"`
	Field     string    `json:"field"`
	Match     string    `json:"match"`
	Pattern   string    `json:"pattern"`
	Action    string    `json:"action"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RSSRuleSyncFrom converts a rule to its canonical payload.
func RSSRuleSyncFrom(r RSSRule) RSSRuleSync {
	_ = normalizeRSSRule(&r)
	return RSSRuleSync{Enabled: r.Enabled, Scope: r.Scope, Folder: r.Folder, FeedKind: r.FeedKind, FeedURL: r.FeedURL, Field: r.Field,
		Match: r.Match, Pattern: r.Pattern, Action: r.Action, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// SyncUpsertRSSRule writes a rule from sync / restore.
func (s *Store) SyncUpsertRSSRule(id string, p RSSRuleSync) error {
	r := RSSRule{ID: id, Enabled: p.Enabled, Scope: p.Scope, Folder: p.Folder, FeedKind: p.FeedKind, FeedURL: p.FeedURL, Field: p.Field,
		Match: p.Match, Pattern: p.Pattern, Action: p.Action, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if err := normalizeRSSRule(&r); err != nil {
		return err
	}
	return s.writeRSSRule(r)
}

// SyncDeleteRSSRule removes a rule from sync.
func (s *Store) SyncDeleteRSSRule(id string) error {
	_, err := s.db().Exec(`DELETE FROM rss_rules WHERE id=?`, id)
	return err
}
