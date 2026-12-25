package practice

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"dashbord/modules/practice/contract"
)

var (
	reLCURL       = regexp.MustCompile(`(?i)leetcode\.(?:cn|com)/problems/([a-z0-9][a-z0-9-]*)`)
	reTaggedSlug  = regexp.MustCompile(`(?i)(?:problem:|slug[=:])([a-z0-9][a-z0-9-]*)`)
	reHyphenSlug  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_-])([a-z0-9]+(?:-[a-z0-9]+)+)(?:$|[^a-z0-9_-])`)
	reExplicitNum = regexp.MustCompile(`(?i)(?:leetcode|lc|力扣)\s*[#＃.\-第]?\s*(\d{1,4})(?:\s*题)?`)
	reChineseNum  = regexp.MustCompile(`第\s*(\d{1,4})\s*题`)
	reHashNum     = regexp.MustCompile(`(?:^|[\s,，、/（(【\[;；:：])(?:#|＃)(\d{1,4})(?:$|[^\d])`)
	reQuotedSeg   = regexp.MustCompile(`[《「【\x60]([^》」】\x60]{2,80})[》」】\x60]`)
	reNumberedSeg = regexp.MustCompile(`(?:^|[\s,，、/（(【\[;；:：])(\d{1,4})\s*[.、]\s*`)
)

var practiceContextHints = []string{
	"刷题", "力扣", "leetcode", "hot100", "hot 100", "热题", "算法题", "做题", "练习题",
	"题单", "每日一题", "算法练习", "面试题", "剑指", "代码随想录", "道题", "lc ", "lc#", "lc-", "lc.",
	"刷 ", "刷1", "刷2", "刷3", "刷4", "刷5", "刷两", "刷三", "刷一", "刷几", "复盘题目", "复习题目",
}

type problemEntry struct {
	problem    PracticeProblem
	title      string // preferred display title (TitleCN or Title)
	titleCNKey string // lowercased TitleCN with spaces stripped
	titleCNLen int    // rune count of titleCNKey
	titleENKey string // lowercased Title
}

type problemResolveIndex struct {
	bySlug      map[string]problemEntry
	byFrontID   map[string]problemEntry
	byTitleCN   map[string]problemEntry
	byTitleEN   map[string]problemEntry
	entries     []problemEntry
	doneToday   map[string]bool
}

func (m *Module) ResolveProblems(req contract.ResolveProblemsReq) contract.ResolveProblemsRes {
	at := req.At
	if at.IsZero() {
		at = m.now()
	}
	problems, _ := m.Store.ListPracticeProblems()
	attempts, _ := m.Store.ListPracticeAttempts("")
	dayStart := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
	doneToday := make(map[string]bool)
	for _, a := range attempts {
		if !a.FinishedAt.Before(dayStart) {
			doneToday[a.Slug] = true
		}
	}
	idx := buildProblemResolveIndex(problems, doneToday)

	res := contract.ResolveProblemsRes{}
	if len(req.Slugs) > 0 {
		res.BySlug = make(map[string]contract.ProblemMatch, len(req.Slugs))
		for _, raw := range req.Slugs {
			slug := strings.ToLower(strings.TrimSpace(raw))
			if e, ok := idx.bySlug[slug]; ok {
				res.BySlug[slug] = idx.toMatch(e)
			}
		}
	}
	if len(req.Items) > 0 {
		res.Matched = make([][]contract.ProblemMatch, len(req.Items))
		for i, item := range req.Items {
			res.Matched[i] = idx.matchText(item.Text, item.Strict)
		}
	}
	return res
}

func buildProblemResolveIndex(problems []PracticeProblem, doneToday map[string]bool) *problemResolveIndex {
	idx := &problemResolveIndex{
		bySlug:    make(map[string]problemEntry, len(problems)),
		byFrontID: make(map[string]problemEntry, len(problems)),
		byTitleCN: make(map[string]problemEntry, len(problems)),
		byTitleEN: make(map[string]problemEntry, len(problems)),
		entries:   make([]problemEntry, 0, len(problems)),
		doneToday: doneToday,
	}
	for _, p := range problems {
		slug := strings.ToLower(strings.TrimSpace(p.Slug))
		if slug == "" {
			continue
		}
		p.Slug = slug
		title := strings.TrimSpace(p.TitleCN)
		if title == "" {
			title = strings.TrimSpace(p.Title)
		}
		if title == "" {
			title = slug
		}
		cnKey := compactLower(p.TitleCN)
		enKey := strings.ToLower(strings.TrimSpace(p.Title))
		e := problemEntry{
			problem:    p,
			title:      title,
			titleCNKey: cnKey,
			titleCNLen: len([]rune(cnKey)),
			titleENKey: enKey,
		}
		idx.bySlug[slug] = e
		if fid := strings.TrimSpace(p.FrontendID); fid != "" {
			if _, exists := idx.byFrontID[fid]; !exists {
				idx.byFrontID[fid] = e
			}
		}
		if cnKey != "" {
			if _, exists := idx.byTitleCN[cnKey]; !exists {
				idx.byTitleCN[cnKey] = e
			}
		}
		if enKey != "" {
			if _, exists := idx.byTitleEN[enKey]; !exists {
				idx.byTitleEN[enKey] = e
			}
		}
		idx.entries = append(idx.entries, e)
	}
	return idx
}

func (idx *problemResolveIndex) toMatch(e problemEntry) contract.ProblemMatch {
	return contract.ProblemMatch{
		Slug:       e.problem.Slug,
		FrontendID: e.problem.FrontendID,
		Title:      e.title,
		Difficulty: e.problem.Difficulty,
		DoneToday:  idx.doneToday[e.problem.Slug],
	}
}

type textSpanMatch struct {
	start int
	end   int
	prio  int // higher priority wins on overlapping spans
	entry problemEntry
}

func (idx *problemResolveIndex) matchText(text string, strict bool) []contract.ProblemMatch {
	text = strings.TrimSpace(text)
	if text == "" || len(idx.entries) == 0 {
		return nil
	}
	lower := strings.ToLower(text)
	inPracticeCtx := !strict || hasPracticeContext(lower)

	var spans []textSpanMatch
	addSpan := func(start, end, prio int, e problemEntry) {
		if start < 0 || end <= start {
			return
		}
		spans = append(spans, textSpanMatch{start: start, end: end, prio: prio, entry: e})
	}

	// 1. LeetCode problem URLs (always high confidence).
	for _, loc := range reLCURL.FindAllStringSubmatchIndex(text, -1) {
		slug := strings.ToLower(text[loc[2]:loc[3]])
		if e, ok := idx.bySlug[slug]; ok {
			addSpan(loc[0], loc[1], 100, e)
		}
	}

	// 2. Explicit problem:<slug> / slug=<slug> tags (always high confidence).
	for _, loc := range reTaggedSlug.FindAllStringSubmatchIndex(text, -1) {
		slug := strings.ToLower(text[loc[2]:loc[3]])
		if e, ok := idx.bySlug[slug]; ok {
			addSpan(loc[0], loc[1], 95, e)
		}
	}

	// 3. Hyphenated slugs like "two-sum" or "lru-cache" (word-bounded, always high confidence).
	for _, loc := range reHyphenSlug.FindAllStringSubmatchIndex(text, -1) {
		slug := strings.ToLower(text[loc[2]:loc[3]])
		if e, ok := idx.bySlug[slug]; ok {
			addSpan(loc[2], loc[3], 90, e)
		}
	}

	// 4. Explicit LeetCode / LC / 力扣 numbers (always high confidence).
	for _, loc := range reExplicitNum.FindAllStringSubmatchIndex(text, -1) {
		fid := strings.TrimLeft(text[loc[2]:loc[3]], "0")
		if e, ok := idx.byFrontID[fid]; ok {
			addSpan(loc[0], loc[1], 85, e)
		}
	}

	// 5. Practice-context problem numbers ("第 42 题", "#146", "146. LRU 缓存").
	if inPracticeCtx {
		for _, loc := range reChineseNum.FindAllStringSubmatchIndex(text, -1) {
			fid := strings.TrimLeft(text[loc[2]:loc[3]], "0")
			if e, ok := idx.byFrontID[fid]; ok {
				addSpan(loc[0], loc[1], 80, e)
			}
		}
		for _, loc := range reHashNum.FindAllStringSubmatchIndex(text, -1) {
			fid := strings.TrimLeft(text[loc[2]:loc[3]], "0")
			if e, ok := idx.byFrontID[fid]; ok {
				addSpan(loc[2], loc[3], 75, e)
			}
		}
	}

	// 6. Numbered title references like "146. LRU 缓存" or "1. 两数之和" (works even in strict mode if title follows).
	for _, loc := range reNumberedSeg.FindAllStringSubmatchIndex(text, -1) {
		fid := strings.TrimLeft(text[loc[2]:loc[3]], "0")
		e, ok := idx.byFrontID[fid]
		if !ok {
			continue
		}
		rest := text[loc[1]:]
		if matchedLen := prefixMatchesEntryTitle(rest, e); matchedLen > 0 {
			addSpan(loc[2], loc[1]+matchedLen, 88, e)
		}
	}

	// 7. Quoted / bracketed titles like 《接雨水》 or 「LRU 缓存」 (works even in strict mode).
	for _, loc := range reQuotedSeg.FindAllStringSubmatchIndex(text, -1) {
		inner := strings.TrimSpace(text[loc[2]:loc[3]])
		ck := compactLower(inner)
		if e, ok := idx.byTitleCN[ck]; ok && e.titleCNLen >= 2 {
			addSpan(loc[0], loc[1], 82, e)
			continue
		}
		ek := strings.ToLower(inner)
		if e, ok := idx.byTitleEN[ek]; ok && len(ek) >= 4 {
			addSpan(loc[0], loc[1], 82, e)
		}
	}

	// 8. Free-text Chinese and English title matching when in practice context.
	if inPracticeCtx {
		compText, compToOrigStart, compToOrigEnd := compactLowerWithOffsets(text)
		for _, e := range idx.entries {
			if e.titleCNLen >= 2 {
				off := 0
				for {
					pos := strings.Index(compText[off:], e.titleCNKey)
					if pos < 0 {
						break
					}
					cStart := off + pos
					cEnd := cStart + len(e.titleCNKey)
					oStart := compToOrigStart[cStart]
					oEnd := compToOrigEnd[cEnd-1]
					// Guard short (2-rune) Chinese titles against substring false positives inside longer words.
					if e.titleCNLen >= 3 || isBoundedSpan(text, oStart, oEnd) {
						addSpan(oStart, oEnd, 60+e.titleCNLen, e)
					}
					off = cEnd
				}
			}
			if len(e.titleENKey) >= 4 {
				off := 0
				for {
					pos := strings.Index(lower[off:], e.titleENKey)
					if pos < 0 {
						break
					}
					oStart := off + pos
					oEnd := oStart + len(e.titleENKey)
					if isASCIIWordBounded(lower, oStart, oEnd) {
						addSpan(oStart, oEnd, 55+min(len(e.titleENKey), 25), e)
					}
					off = oEnd
				}
			}
		}
	}

	if len(spans) == 0 {
		return nil
	}

	// Resolve overlaps: prefer longer spans first, then higher priority, then earlier position.
	sort.Slice(spans, func(i, j int) bool {
		li, lj := spans[i].end-spans[i].start, spans[j].end-spans[j].start
		if li != lj {
			return li > lj
		}
		if spans[i].prio != spans[j].prio {
			return spans[i].prio > spans[j].prio
		}
		return spans[i].start < spans[j].start
	})

	var kept []textSpanMatch
	for _, sp := range spans {
		overlaps := false
		for _, k := range kept {
			if sp.start < k.end && k.start < sp.end {
				overlaps = true
				break
			}
		}
		if !overlaps {
			kept = append(kept, sp)
		}
	}

	// Restore order of appearance in text and dedupe by slug.
	sort.Slice(kept, func(i, j int) bool { return kept[i].start < kept[j].start })
	seen := make(map[string]bool, len(kept))
	out := make([]contract.ProblemMatch, 0, len(kept))
	for _, sp := range kept {
		if seen[sp.entry.problem.Slug] {
			continue
		}
		seen[sp.entry.problem.Slug] = true
		out = append(out, idx.toMatch(sp.entry))
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func hasPracticeContext(lower string) bool {
	for _, h := range practiceContextHints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

func compactLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func compactLowerWithOffsets(s string) (string, []int, []int) {
	var b strings.Builder
	b.Grow(len(s))
	starts := make([]int, 0, len(s))
	ends := make([]int, 0, len(s))
	for i, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		rLen := len(string(r))
		lr := string(unicode.ToLower(r))
		b.WriteString(lr)
		for range len(lr) {
			starts = append(starts, i)
			ends = append(ends, i+rLen)
		}
	}
	return b.String(), starts, ends
}

func prefixMatchesEntryTitle(rest string, e problemEntry) int {
	if e.titleCNKey != "" {
		comp, _, ends := compactLowerWithOffsets(rest)
		if strings.HasPrefix(comp, e.titleCNKey) && len(e.titleCNKey) <= len(ends) {
			return ends[len(e.titleCNKey)-1]
		}
	}
	if e.titleENKey != "" && len(e.titleENKey) >= 4 {
		low := strings.ToLower(rest)
		if strings.HasPrefix(low, e.titleENKey) && isASCIIWordBounded(low, 0, len(e.titleENKey)) {
			return len(e.titleENKey)
		}
	}
	return 0
}

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isASCIIWordBounded(s string, start, end int) bool {
	if start > 0 && isASCIIWordChar(s[start-1]) {
		return false
	}
	if end < len(s) && isASCIIWordChar(s[end]) {
		return false
	}
	return true
}

func isBoundedSpan(s string, start, end int) bool {
	if start > 0 {
		prev := []rune(s[:start])
		r := prev[len(prev)-1]
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) {
			return false
		}
	}
	if end < len(s) {
		for _, r := range s[end:] {
			if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) {
				return false
			}
			break
		}
	}
	return true
}
