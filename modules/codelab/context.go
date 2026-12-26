package codelab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"

)

func decodeJSON(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// extractJSONArray decodes the JSON array in an AI reply item by item, skipping malformed items.
func extractJSONArray[T any](text string) []T {
	i, j := strings.Index(text, "["), strings.LastIndex(text, "]")
	if i < 0 || j <= i {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal([]byte(text[i:j+1]), &raws) != nil {
		return nil
	}
	var out []T
	for _, raw := range raws {
		var v T
		if json.Unmarshal(raw, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// BuildFileContext describes a whole file for the AI within limit characters: its main types and
// functions, biggest first, shown in file order. Files without symbols are cut from the top.
func BuildFileContext(res *AnalysisResult, repoDir, file string, limit int) string {
	full, _, err := resolveSafeRepoPath(repoDir, file)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var syms []SymbolDef
	if res != nil {
		for _, s := range res.Symbols {
			if s.File == file && s.Line >= 1 && s.End <= len(lines) {
				syms = append(syms, s)
			}
		}
	}
	if len(syms) == 0 {
		return truncateRunes(numbered(lines, 1, len(lines)), limit)
	}
	sort.SliceStable(syms, func(i, j int) bool { return syms[i].End-syms[i].Line > syms[j].End-syms[j].Line })
	var picked []SymbolDef
	used := 0
	for _, s := range syms {
		size := len([]rune(numbered(lines, s.Line, s.End)))
		if used+size > limit {
			if len(picked) == 0 { // one huge function: its beginning still beats nothing
				return truncateRunes(numbered(lines, s.Line, s.End), limit)
			}
			continue
		}
		used += size
		picked = append(picked, s)
	}
	sort.Slice(picked, func(i, j int) bool { return picked[i].Line < picked[j].Line })
	var sb strings.Builder
	for _, s := range picked {
		fmt.Fprintf(&sb, "// %s (%s:%d-%d)\n%s\n", s.Full, s.File, s.Line, s.End, numbered(lines, s.Line, s.End))
	}
	return sb.String()
}

func numbered(lines []string, from, to int) string {
	var sb strings.Builder
	for ln := from; ln <= to && ln <= len(lines); ln++ {
		fmt.Fprintf(&sb, "%4d | %s\n", ln, lines[ln-1])
	}
	return sb.String()
}

// BuildRouteContext stitches together focused snippets from the files referenced by a reading
// route so route-level quizzes can test cross-file understanding within limit runes.
func BuildRouteContext(res *AnalysisResult, repoDir string, rt *CodelabRoute, limit int) string {
	if rt == nil || len(rt.Steps) == 0 {
		return ""
	}
	perStep := limit / max(1, len(rt.Steps))
	if perStep < 600 {
		perStep = 600
	}
	var sb strings.Builder
	used := 0
	for i, st := range rt.Steps {
		if used >= limit-200 {
			break
		}
		var body string
		if st.Line >= 1 {
			end := st.EndLine
			if end < st.Line {
				end = st.Line + 50
			}
			body, _, _ = execReadFileRange(repoDir, st.File, max(1, st.Line-5), end+10)
		}
		if body == "" {
			body = BuildFileContext(res, repoDir, st.File, perStep)
		}
		if body == "" {
			continue
		}
		title := firstNonEmpty(st.Title, st.Symbol)
		header := fmt.Sprintf("// Step %d: %s (%s:%d)\n", i+1, title, st.File, st.Line)
		chunk := header + truncateRunes(body, min(perStep, limit-used)) + "\n\n"
		sb.WriteString(chunk)
		used += len([]rune(chunk))
	}
	return sb.String()
}

// validRouteSteps keeps the steps of an AI route that point at real files in the repository
// (language-agnostic, respecting subdir) and aligns line numbers using actual file lengths and
// Go symbol definitions when available.
func validRouteSteps(steps []CodelabRouteStep, repoDir, subdir string, res *AnalysisResult) []CodelabRouteStep {
	sd := cleanSubdir(subdir)
	allFiles, _ := repoTree(repoDir)
	scoped := filterTreeBySubdir(allFiles, sd)
	if len(scoped) == 0 {
		scoped = allFiles
	}
	exists := map[string]bool{}
	byBase := map[string][]string{}
	for _, f := range scoped {
		exists[f.Path] = true
		byBase[path.Base(f.Path)] = append(byBase[path.Base(f.Path)], f.Path)
	}
	// Also include any Go analysis files in case tree was truncated.
	if res != nil {
		for _, f := range res.Files {
			if !exists[f.Path] && inSubdir(f.Path, sd) {
				exists[f.Path] = true
				byBase[path.Base(f.Path)] = append(byBase[path.Base(f.Path)], f.Path)
			}
		}
	}

	lineCountCache := map[string]int{}
	fileLines := func(rel string) int {
		if n, ok := lineCountCache[rel]; ok {
			return n
		}
		full, _, err := resolveSafeRepoPath(repoDir, rel)
		if err != nil {
			lineCountCache[rel] = 0
			return 0
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			lineCountCache[rel] = 0
			return 0
		}
		n := strings.Count(string(raw), "\n") + 1
		lineCountCache[rel] = n
		return n
	}

	find := func(symbol, file string) (SymbolDef, int) {
		if res == nil || len(res.Symbols) == 0 {
			return SymbolDef{}, 0
		}
		name := strings.Trim(strings.ReplaceAll(strings.TrimSuffix(symbol, "()"), "*", ""), "() ")
		name = strings.NewReplacer("(", "", ")", "").Replace(name)
		if name == "" {
			return SymbolDef{}, 0
		}
		short := name[strings.LastIndex(name, ".")+1:]
		var exact, loose []SymbolDef
		for _, s := range res.Symbols {
			if file != "" && s.File != file {
				continue
			}
			if s.Full == name || s.Name == name || strings.HasSuffix(s.Full, "."+name) {
				exact = append(exact, s)
			} else if s.Name == short {
				loose = append(loose, s)
			}
		}
		if len(exact) == 0 {
			exact = loose
		}
		if len(exact) == 0 {
			return SymbolDef{}, 0
		}
		return exact[0], len(exact)
	}

	out := []CodelabRouteStep{}
	for _, st := range steps {
		st.File = normalizeRelPath(st.File)
		st.Title = strings.TrimSpace(st.Title)
		st.Symbol = strings.TrimSpace(st.Symbol)
		st.Guide = strings.TrimSpace(st.Guide)
		st.Transition = strings.TrimSpace(st.Transition)
		st.Question = strings.TrimSpace(st.Question)
		var pts []string
		for _, pt := range st.FocusPoints {
			if t := strings.TrimSpace(pt); t != "" {
				pts = append(pts, t)
			}
		}
		st.FocusPoints = pts

		if !exists[st.File] {
			if same := byBase[path.Base(st.File)]; len(same) == 1 {
				st.File = same[0]
			} else if def, n := find(st.Symbol, ""); n == 1 && exists[def.File] {
				st.File = def.File
			} else {
				continue
			}
		}

		maxLines := fileLines(st.File)
		if def, n := find(st.Symbol, st.File); n > 0 {
			st.Line = def.Line
			if st.EndLine < st.Line && def.End >= def.Line {
				st.EndLine = min(def.End, def.Line+80)
			}
		} else {
			if st.Line < 1 || (maxLines > 0 && st.Line > maxLines) {
				st.Line = 1
			}
		}
		if st.EndLine > 0 {
			if st.EndLine < st.Line {
				st.EndLine = st.Line
			}
			if maxLines > 0 && st.EndLine > maxLines {
				st.EndLine = maxLines
			}
		}
		if st.EstMin < 1 || st.EstMin > 120 {
			st.EstMin = 10
		}
		out = append(out, st)
	}
	return out
}

// validateGuidePaths removes hallucinated file paths from an AI-generated CodelabGuide against
// the real repository tree (respecting subdir).
func validateGuidePaths(g *CodelabGuide, repoDir, subdir string) {
	if g == nil {
		return
	}
	sd := cleanSubdir(subdir)
	allFiles, _ := repoTree(repoDir)
	scoped := filterTreeBySubdir(allFiles, sd)
	if len(scoped) == 0 {
		scoped = allFiles
	}
	exists := map[string]bool{}
	byBase := map[string][]string{}
	for _, f := range scoped {
		exists[f.Path] = true
		byBase[path.Base(f.Path)] = append(byBase[path.Base(f.Path)], f.Path)
	}
	resolve := func(raw string) (string, bool) {
		p := normalizeRelPath(raw)
		if p == "" {
			return "", false
		}
		if exists[p] {
			return p, true
		}
		if same := byBase[path.Base(p)]; len(same) == 1 {
			return same[0], true
		}
		return "", false
	}

	var entries []GuideEntry
	seenEntry := map[string]bool{}
	for _, e := range g.EntryFiles {
		if p, ok := resolve(e.Path); ok && !seenEntry[p] {
			seenEntry[p] = true
			e.Path = p
			e.Role = strings.TrimSpace(e.Role)
			if e.Line < 1 {
				e.Line = 1
			}
			entries = append(entries, e)
		}
	}
	g.EntryFiles = entries

	var mods []GuideModule
	for _, mod := range g.Modules {
		mod.Name = strings.TrimSpace(mod.Name)
		mod.Role = strings.TrimSpace(mod.Role)
		mod.SuggestedGoal = strings.TrimSpace(mod.SuggestedGoal)
		if mod.Name == "" {
			continue
		}
		var kfs []string
		seen := map[string]bool{}
		for _, kf := range mod.KeyFiles {
			if p, ok := resolve(kf); ok && !seen[p] {
				seen[p] = true
				kfs = append(kfs, p)
			}
		}
		mod.KeyFiles = kfs
		mods = append(mods, mod)
	}
	g.Modules = mods

	var links []GuideDiagramLink
	for _, dl := range g.DiagramLinks {
		dl.Label = strings.TrimSpace(dl.Label)
		if p, ok := resolve(dl.Path); ok && dl.Label != "" {
			dl.Path = p
			if dl.Line < 1 {
				dl.Line = 1
			}
			links = append(links, dl)
		}
	}
	g.DiagramLinks = links

	var presets []GuideRoutePreset
	for _, rt := range g.RecommendedRoutes {
		rt.Title = strings.TrimSpace(rt.Title)
		rt.Goal = strings.TrimSpace(rt.Goal)
		if rt.Title == "" || rt.Goal == "" {
			continue
		}
		if rt.EstMin < 5 || rt.EstMin > 240 {
			rt.EstMin = 25
		}
		presets = append(presets, rt)
	}
	g.RecommendedRoutes = presets
}
