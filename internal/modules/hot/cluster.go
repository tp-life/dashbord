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
	ta, tb := titleTokens(a), titleTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for k := range ta {
		if _, ok := tb[k]; ok {
			inter++
		}
	}
	union := len(ta) + len(tb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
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
}

const (
	clusterTimeWindowSec = 48 * 3600
	titleMergeThreshold  = 0.60
)

// ClusterAndScore clusters recent items across platforms, computes trend badges & scores,
// applies watch/block keywords, and sorts descending by aggregate score.
func ClusterAndScore(
	items []store.HotItem,
	samples map[string][]store.HotSample,
	keywords []store.HotKeyword,
	seen map[string]bool,
	sourceCategory func(sourceID string) string,
	now time.Time,
) []ClusterView {
	if len(items) == 0 {
		return []ClusterView{}
	}
	nowUnix := now.UTC().Unix()
	oneHourAgo := nowUnix - 3600

	var watchWords, blockWords []string
	for _, kw := range keywords {
		w := strings.TrimSpace(kw.Word)
		if w == "" {
			continue
		}
		if kw.Kind == "block" {
			blockWords = append(blockWords, strings.ToLower(w))
		} else {
			watchWords = append(watchWords, w)
		}
	}

	// Count list size N per source for normalized rank score s = 1 - (rank-1)/N.
	sourceN := map[string]int{}
	for _, it := range items {
		if it.LastRank > sourceN[it.Source] {
			sourceN[it.Source] = it.LastRank
		}
	}

	// Compute heat growth threshold (top 20% per source) for rising detection.
	heatRates := map[string][]float64{}
	itemHeatRate := map[string]float64{}
	itemRankDelta := map[string]int{}
	for _, it := range items {
		sps := samples[it.ID]
		if len(sps) < 2 {
			continue
		}
		// Find sample closest to 1 hour ago (or earliest sample if < 1h old).
		ref := sps[0]
		for _, sp := range sps {
			if sp.TS <= oneHourAgo {
				ref = sp
			} else {
				break
			}
		}
		if ref.Rank > 0 && it.LastRank > 0 {
			itemRankDelta[it.ID] = ref.Rank - it.LastRank
		}
		dt := float64(it.LastSeen - ref.TS)
		if dt >= 300 && it.LastHeat > ref.Heat {
			rate := (it.LastHeat - ref.Heat) / (dt / 3600.0)
			itemHeatRate[it.ID] = rate
			heatRates[it.Source] = append(heatRates[it.Source], rate)
		}
	}
	heatTop20 := map[string]float64{}
	for src, rates := range heatRates {
		if len(rates) < 3 {
			continue
		}
		sort.Float64s(rates)
		idx := int(math.Floor(float64(len(rates)) * 0.8))
		if idx >= len(rates) {
			idx = len(rates) - 1
		}
		heatTop20[src] = rates[idx]
	}

	// Cluster items by canonical URL first, then by title similarity >= 0.6 within 48h.
	type group struct {
		items []store.HotItem
	}
	var groups []*group
	byURL := map[string]*group{}

	for _, it := range items {
		// Filter out blocked items early.
		tl := strings.ToLower(it.Title)
		blocked := false
		for _, bw := range blockWords {
			if strings.Contains(tl, bw) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if it.CanonicalURL != "" {
			if g, ok := byURL[it.CanonicalURL]; ok {
				g.items = append(g.items, it)
				continue
			}
		}
		var matched *group
		for _, g := range groups {
			rep := g.items[0]
			dt := it.LastSeen - rep.LastSeen
			if dt < 0 {
				dt = -dt
			}
			if dt > clusterTimeWindowSec {
				continue
			}
			if TitleSimilarity(it.Title, rep.Title) >= titleMergeThreshold {
				matched = g
				break
			}
		}
		if matched != nil {
			matched.items = append(matched.items, it)
		} else {
			g := &group{items: []store.HotItem{it}}
			groups = append(groups, g)
			if it.CanonicalURL != "" {
				byURL[it.CanonicalURL] = g
			}
		}
	}

	out := make([]ClusterView, 0, len(groups))
	for _, g := range groups {
		// Deduplicate per source (keep best rank) and pick representative item (highest normalized s).
		platSet := map[string]bool{}
		var platforms []string
		bestS := -1.0
		rep := g.items[0]
		firstSeen := g.items[0].FirstSeen
		lastSeen := g.items[0].LastSeen
		bestDelta := 0
		rising := false
		isTech := false
		hnID := ""

		for _, it := range g.items {
			if !platSet[it.Source] {
				platSet[it.Source] = true
				platforms = append(platforms, it.Source)
			}
			if sourceCategory(it.Source) == "tech" {
				isTech = true
			}
			n := sourceN[it.Source]
			if n < 1 {
				n = 20
			}
			s := 1.0 - float64(it.LastRank-1)/float64(n)
			if s < 0.05 {
				s = 0.05
			}
			if s > bestS {
				bestS = s
				rep = it
			}
			if it.FirstSeen > 0 && (firstSeen == 0 || it.FirstSeen < firstSeen) {
				firstSeen = it.FirstSeen
			}
			if it.LastSeen > lastSeen {
				lastSeen = it.LastSeen
			}
			d := itemRankDelta[it.ID]
			if d > bestDelta {
				bestDelta = d
			}
			if d >= 5 {
				rising = true
			}
			if thr, ok := heatTop20[it.Source]; ok && thr > 0 && itemHeatRate[it.ID] >= thr {
				rising = true
			}
			if it.Source == "hackernews" && it.Extra != nil {
				if rawID, ok := it.Extra["hn_id"]; ok && hnID == "" {
					hnID = toString(rawID)
				}
			}
		}

		isNew := firstSeen > 0 && (nowUnix-firstSeen) <= 30*60
		persistent := firstSeen > 0 && (nowUnix-firstSeen) >= 24*3600
		cross := len(platforms) >= 2

		score := bestS * (1.0 + 0.5*float64(len(platforms)-1))
		if rising {
			score += 0.25
		}
		if isNew {
			score += 0.15
		}

		// Watch keyword matches (case-insensitive substring).
		var matchedKW []string
		kwSeen := map[string]bool{}
		for _, it := range g.items {
			tl := strings.ToLower(it.Title)
			for _, w := range watchWords {
				wl := strings.ToLower(w)
				if !kwSeen[wl] && strings.Contains(tl, wl) {
					kwSeen[wl] = true
					matchedKW = append(matchedKW, w)
				}
			}
		}

		// Build 24h sparkline from representative item samples.
		cut24h := nowUnix - 24*3600
		var spark []SparkPoint
		for _, sp := range samples[rep.ID] {
			if sp.TS >= cut24h {
				spark = append(spark, SparkPoint{TS: sp.TS, Rank: sp.Rank, Heat: sp.Heat})
			}
		}

		cat := "general"
		if isTech {
			cat = "tech"
		}
		sum := sha1.Sum([]byte(rep.ID))
		cid := hex.EncodeToString(sum[:8])
		out = append(out, ClusterView{
			ID:              cid,
			Title:           rep.Title,
			URL:             rep.URL,
			Desc:            rep.Desc,
			Category:        cat,
			Platforms:       platforms,
			Items:           g.items,
			Score:           math.Round(score*1000) / 1000,
			RankDelta:       bestDelta,
			Rising:          rising,
			IsNew:           isNew,
			Persistent:      persistent,
			CrossPlatform:   cross,
			MatchedKeywords: matchedKW,
			FirstSeen:       firstSeen,
			LastSeen:        lastSeen,
			Sparkline:       spark,
			Seen:            seen[rep.ID] || seen[cid],
			HNItemID:        hnID,
		})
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
