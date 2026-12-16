package hot

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"dashbord/internal/store"
)

// CanonicalizeURL strips tracking query parameters (utm_*, spm, ref, etc.),
// mobile subdomain prefixes (m., mobile.), fragments, and trailing slashes.
func CanonicalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "http" {
		u.Scheme = "https"
	}
	host := strings.ToLower(u.Hostname())
	for _, p := range []string{"www.", "m.", "mobile.", "old."} {
		host = strings.TrimPrefix(host, p)
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	u.Fragment = ""
	if u.Path != "/" {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	q := u.Query()
	for k := range q {
		kl := strings.ToLower(k)
		if strings.HasPrefix(kl, "utm_") || kl == "spm" || kl == "from" || kl == "ref" || kl == "source" || kl == "vd_source" || kl == "share_source" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

var topicHashRe = regexp.MustCompile(`#([^#]+)#`)

// NormalizeTitle strips #topics#, punctuation, emojis, and collapses spaces for similarity checks.
func NormalizeTitle(s string) string {
	s = topicHashRe.ReplaceAllString(s, " $1 ")
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Han, r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// titleTokens returns CJK character bigrams plus ASCII/alphanumeric words.
func titleTokens(s string) map[string]struct{} {
	norm := NormalizeTitle(s)
	out := map[string]struct{}{}
	if norm == "" {
		return out
	}
	var hanRun []rune
	var latinRun []rune
	flushHan := func() {
		if len(hanRun) == 1 {
			out[string(hanRun)] = struct{}{}
		} else {
			for i := 0; i < len(hanRun)-1; i++ {
				out[string(hanRun[i:i+2])] = struct{}{}
			}
		}
		hanRun = hanRun[:0]
	}
	flushLatin := func() {
		if len(latinRun) >= 2 {
			w := string(latinRun)
			if !isStopWord(w) {
				out[w] = struct{}{}
			}
		}
		latinRun = latinRun[:0]
	}
	for _, r := range norm {
		switch {
		case unicode.Is(unicode.Han, r):
			flushLatin()
			hanRun = append(hanRun, r)
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			flushHan()
			latinRun = append(latinRun, r)
		default:
			flushHan()
			flushLatin()
		}
	}
	flushHan()
	flushLatin()
	return out
}

func isStopWord(w string) bool {
	switch w {
	case "the", "and", "for", "with", "that", "this", "from", "are", "was", "were", "have", "has", "not", "you", "your", "how", "why", "what", "when", "into", "about", "using":
		return true
	default:
		return false
	}
}

// TitleSimilarity computes Jaccard similarity between two titles using CJK bigrams and ASCII words.
func TitleSimilarity(a, b string) float64 {
	return tokenSimilarity(titleTokens(a), titleTokens(b))
}

func tokenSimilarity(ta, tb map[string]struct{}) float64 {
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			inter++
		}
	}
	return float64(inter) / float64(len(ta)+len(tb)-inter)
}

// ItemID returns sha1(source | canonical_url) or sha1(source | normalized_title) when URL is empty.
func ItemID(source, canonicalURL, title string) string {
	key := canonicalURL
	if key == "" {
		key = NormalizeTitle(title)
	}
	sum := sha1.Sum([]byte(source + "|" + key))
	return hex.EncodeToString(sum[:])
}

// SparkPoint is a single time-rank sample for a 24h rank chart.
type SparkPoint struct {
	TS   int64   `json:"ts"`
	Rank int     `json:"rank"`
	Heat float64 `json:"heat"`
}

// ClusterView is one aggregated, scored, cross-platform hot topic.
type ClusterView struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	URL             string          `json:"url"`
	Desc            string          `json:"desc,omitempty"`
	Category        string          `json:"category"` // tech | general
	Platforms       []string        `json:"platforms"`
	Items           []store.HotItem `json:"items"`
	Score           float64         `json:"score"`
	RankDelta       int             `json:"rank_delta"` // positive = moved up N ranks vs 1h ago
	Rising          bool            `json:"rising"`
	IsNew           bool            `json:"is_new"`
	Persistent      bool            `json:"persistent"`
	CrossPlatform   bool            `json:"cross_platform"`
	MatchedKeywords []string        `json:"matched_keywords,omitempty"`
	FirstSeen       int64           `json:"first_seen"`
	LastSeen        int64           `json:"last_seen"`
	Sparkline       []SparkPoint    `json:"sparkline,omitempty"`
	Seen            bool            `json:"seen,omitempty"`
	HNItemID        string          `json:"hn_item_id,omitempty"`
	OffList         bool            `json:"off_list,omitempty"` // no longer on any list (search / history)
}

const (
	titleMergeThreshold = 0.60

	risingRankDelta = 5         // ranks gained within about an hour
	risingHeatDelta = 2         // ranks gained by an item whose heat grows fastest
	risingMinRef    = 30 * 60   // a reference sample is at least this old
	risingMaxRef    = 6 * 3600  // and at most this old
	risingHeatShare = 0.1       // fastest growing share of a source
	newWindow       = 30 * 60   // seconds an item counts as new
	persistentAfter = 24 * 3600 // seconds on the list
	persistentShare = 0.9       // of the source's samples in the last day
)

// clusterInput is everything the pure ranking needs.
type clusterInput struct {
	Items    []store.HotItem // on the lists right now
	Samples  map[string][]store.HotSample
	Keywords []store.HotKeyword
	Seen     map[string]bool   // item IDs
	Merges   map[string]string // item ID → AI merge group
	Baseline map[string]int64  // source → time of its first sample; those items are not new
	Now      time.Time
}

// groupItems joins items about the same topic: same canonical URL, similar title, or the same AI merge
// group. Groups and their items come in order of first appearance.
func groupItems(items []store.HotItem, merges map[string]string) [][]store.HotItem {
	items = append([]store.HotItem(nil), items...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].FirstSeen != items[j].FirstSeen {
			return items[i].FirstSeen < items[j].FirstSeen
		}
		return items[i].ID < items[j].ID
	})
	parent := make([]int, len(items))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			i = parent[i]
		}
		return i
	}
	// The earliest item stays the root.
	union := func(i, j int) {
		i, j = find(i), find(j)
		if i > j {
			i, j = j, i
		}
		parent[j] = i
	}
	tokens := make([]map[string]struct{}, len(items))
	byURL, byMerge := map[string]int{}, map[string]int{}
	for i, it := range items {
		tokens[i] = titleTokens(it.Title)
		if it.CanonicalURL != "" {
			if j, ok := byURL[it.CanonicalURL]; ok {
				union(i, j)
			} else {
				byURL[it.CanonicalURL] = i
			}
		}
		if g := merges[it.ID]; g != "" {
			if j, ok := byMerge[g]; ok {
				union(i, j)
			} else {
				byMerge[g] = i
			}
		}
		// Titles are compared with the first item of each topic only, so chains cannot drift.
		for j := 0; j < i && parent[i] == i; j++ {
			if parent[j] == j && tokenSimilarity(tokens[i], tokens[j]) >= titleMergeThreshold {
				union(i, j)
			}
		}
	}
	var out [][]store.HotItem
	at := map[int]int{}
	for i, it := range items {
		r := find(i)
		k, ok := at[r]
		if !ok {
			k = len(out)
			at[r] = k
			out = append(out, nil)
		}
		out[k] = append(out[k], it)
	}
	return out
}

func newClusterID(itemID string) string {
	sum := sha1.Sum([]byte(itemID))
	return hex.EncodeToString(sum[:8])
}

// assignClusterIDs gives every group a stable ID: the one its earliest member already has, else one
// derived from that member. It sets ClusterID on the items and returns the changed ones.
func assignClusterIDs(groups [][]store.HotItem) map[string]string {
	changed := map[string]string{}
	used := map[string]bool{}
	for _, g := range groups {
		id := ""
		for _, it := range g {
			if it.ClusterID != "" && !used[it.ClusterID] {
				id = it.ClusterID
				break
			}
		}
		// A topic that split off needs an ID of its own.
		for i := 0; id == "" && i < len(g); i++ {
			if c := newClusterID(g[i].ID); !used[c] {
				id = c
			}
		}
		if id == "" {
			id = newClusterID(g[0].ID + "|split")
		}
		used[id] = true
		for i := range g {
			if g[i].ClusterID != id {
				g[i].ClusterID = id
				changed[g[i].ID] = id
			}
		}
	}
	return changed
}

// trend is the movement of one item against about an hour earlier.
type trend struct {
	delta  int
	rising bool
}

func computeTrends(items []store.HotItem, samples map[string][]store.HotSample) map[string]trend {
	out := map[string]trend{}
	rates := map[string]float64{}
	bySource := map[string][]float64{}
	for _, it := range items {
		if MetaFor(it.Source).Chronological {
			continue
		}
		// The newest sample at least ~1 hour old; early on, the oldest one that is old enough.
		var ref *store.HotSample
		sps := samples[it.ID]
		for i := range sps {
			age := it.LastSeen - sps[i].TS
			if age > risingMaxRef || age < risingMinRef {
				continue
			}
			if ref == nil || age >= 55*60 {
				ref = &sps[i]
			}
		}
		if ref == nil || ref.Rank <= 0 || it.LastRank <= 0 {
			continue
		}
		t := trend{delta: ref.Rank - it.LastRank}
		t.rising = t.delta >= risingRankDelta
		out[it.ID] = t
		if it.LastHeat > ref.Heat {
			r := (it.LastHeat - ref.Heat) / float64(it.LastSeen-ref.TS)
			rates[it.ID] = r
			bySource[it.Source] = append(bySource[it.Source], r)
		}
	}
	for _, it := range items {
		list := bySource[it.Source]
		t, r := out[it.ID], rates[it.ID]
		// Heat alone says little (votes only go up), so the item must be climbing as well.
		if t.rising || t.delta < risingHeatDelta || r <= 0 || len(list) < 5 {
			continue
		}
		faster := 0
		for _, v := range list {
			if v > r {
				faster++
			}
		}
		if float64(faster) < float64(len(list))*risingHeatShare {
			t.rising = true
			out[it.ID] = t
		}
	}
	return out
}

// rankClusters scores groups, applies watch / block words and sorts by score.
func rankClusters(groups [][]store.HotItem, in clusterInput) []ClusterView {
	nowUnix := in.Now.UTC().Unix()
	watch, block := store.HotWords(in.Keywords)

	sourceN := map[string]int{}
	sampledAt := map[string]map[int64]bool{}
	var all []store.HotItem
	for _, g := range groups {
		for _, it := range g {
			all = append(all, it)
			sourceN[it.Source] = max(sourceN[it.Source], it.LastRank)
			if sampledAt[it.Source] == nil {
				sampledAt[it.Source] = map[int64]bool{}
			}
			for _, sp := range in.Samples[it.ID] {
				sampledAt[it.Source][sp.TS] = true
			}
		}
	}
	trends := computeTrends(all, in.Samples)

	out := make([]ClusterView, 0, len(groups))
	for _, g := range groups {
		c := ClusterView{ID: g[0].ClusterID, Category: "general"}
		bestS := -1.0
		platforms := map[string]bool{}
		matched := map[string]bool{}
		fresh := true
		for _, it := range g {
			if len(store.HotMatches(it.Title, block)) > 0 {
				continue
			}
			c.Items = append(c.Items, it)
			if !platforms[it.Source] {
				platforms[it.Source] = true
				c.Platforms = append(c.Platforms, it.Source)
			}
			if MetaFor(it.Source).Category == "tech" {
				c.Category = "tech"
			}
			// Heat is not comparable between platforms, positions are.
			s := max(0.05, 1-float64(it.LastRank-1)/float64(max(1, sourceN[it.Source])))
			if s > bestS {
				bestS = s
				c.Title, c.URL, c.Desc = it.Title, it.URL, it.Desc
				c.Sparkline = nil
				for _, sp := range in.Samples[it.ID] {
					if sp.TS >= nowUnix-24*3600 {
						c.Sparkline = append(c.Sparkline, SparkPoint{TS: sp.TS, Rank: sp.Rank, Heat: sp.Heat})
					}
				}
			}
			if c.FirstSeen == 0 || it.FirstSeen < c.FirstSeen {
				c.FirstSeen = it.FirstSeen
			}
			c.LastSeen = max(c.LastSeen, it.LastSeen)
			t := trends[it.ID]
			c.RankDelta = max(c.RankDelta, t.delta)
			c.Rising = c.Rising || t.rising
			if nowUnix-it.FirstSeen > newWindow || it.FirstSeen <= in.Baseline[it.Source] {
				fresh = false
			}
			if n := len(sampledAt[it.Source]); n > 0 && nowUnix-it.FirstSeen >= persistentAfter &&
				float64(len(in.Samples[it.ID])) >= persistentShare*float64(n) {
				c.Persistent = true
			}
			c.Seen = c.Seen || in.Seen[it.ID]
			if it.Source == "hackernews" && c.HNItemID == "" && it.Extra["hn_id"] != nil {
				c.HNItemID = toString(it.Extra["hn_id"])
			}
			for _, w := range store.HotMatches(it.Title, watch) {
				if !matched[w] {
					matched[w] = true
					c.MatchedKeywords = append(c.MatchedKeywords, w)
				}
			}
		}
		if len(c.Items) == 0 {
			continue
		}
		c.IsNew = fresh
		c.CrossPlatform = len(c.Platforms) >= 2
		score := bestS * (1 + 0.5*float64(len(c.Platforms)-1))
		if c.Rising {
			score += 0.25
		}
		if c.IsNew {
			score += 0.15
		}
		c.Score = math.Round(score*1000) / 1000
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].LastSeen > out[j].LastSeen
	})
	return out
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	case int:
		return fmt.Sprintf("%d", x)
	case int64:
		return fmt.Sprintf("%d", x)
	default:
		return fmt.Sprint(v)
	}
}
