package practice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
)

const leetcodeGraphQLURL = "https://leetcode.cn/graphql/"

// CommunitySolution is a cached LeetCode CN community solution summary (never synced).
type CommunitySolution struct {
	Slug    string   `json:"slug"`
	Title   string   `json:"title"`
	Author  string   `json:"author"`
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
	Upvotes int      `json:"upvotes"`
	URL     string   `json:"url"`
}

// LeetCodeClient fetches problem metadata, statements, daily problem, and community solutions from leetcode.cn.
type LeetCodeClient struct {
	httpClient *http.Client
	endpoint   string
	minGap     time.Duration // pause between requests
	mu         sync.Mutex
	lastReq    time.Time
}

func NewLeetCodeClient(httpClient *http.Client) *LeetCodeClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 12 * time.Second}
	}
	return &LeetCodeClient{
		httpClient: httpClient,
		endpoint:   leetcodeGraphQLURL,
		minGap:     400 * time.Millisecond,
	}
}

func (c *LeetCodeClient) doGraphQL(ctx context.Context, query string, variables map[string]any, out any) error {
	// Gentle rate-limiting (1 req / minGap)
	c.mu.Lock()
	if since := time.Since(c.lastReq); since < c.minGap {
		time.Sleep(c.minGap - since)
	}
	c.lastReq = time.Now()
	c.mu.Unlock()

	body, _ := json.Marshal(map[string]any{
		"query":     query,
		"variables": variables,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://leetcode.cn")
	req.Header.Set("Referer", "https://leetcode.cn/problemset/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Dashbord/1.0)")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("leetcode.cn HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// FetchDaily fetches today's LeetCode CN daily challenge problem.
func (c *LeetCodeClient) FetchDaily(ctx context.Context) (*store.PracticeProblem, string, error) {
	const q = `query questionOfToday {
		todayRecord {
			date
			question {
				questionFrontendId
				title
				translatedTitle
				titleSlug
				difficulty
				isPaidOnly
				topicTags { name translatedName }
			}
		}
	}`
	var resp struct {
		Data struct {
			TodayRecord []struct {
				Date     string `json:"date"`
				Question struct {
					FrontendID      string `json:"questionFrontendId"`
					Title           string `json:"title"`
					TranslatedTitle string `json:"translatedTitle"`
					TitleSlug       string `json:"titleSlug"`
					Difficulty      string `json:"difficulty"`
					IsPaidOnly      bool   `json:"isPaidOnly"`
					TopicTags       []struct {
						Name           string `json:"name"`
						TranslatedName string `json:"translatedName"`
					} `json:"topicTags"`
				} `json:"question"`
			} `json:"todayRecord"`
		} `json:"data"`
	}
	if err := c.doGraphQL(ctx, q, nil, &resp); err != nil {
		return nil, "", err
	}
	if len(resp.Data.TodayRecord) == 0 || resp.Data.TodayRecord[0].Question.TitleSlug == "" {
		return nil, "", fmt.Errorf("empty todayRecord")
	}
	rec := resp.Data.TodayRecord[0]
	tags := make([]string, 0, len(rec.Question.TopicTags))
	for _, t := range rec.Question.TopicTags {
		if t.TranslatedName != "" {
			tags = append(tags, t.TranslatedName)
		} else if t.Name != "" {
			tags = append(tags, t.Name)
		}
	}
	return &store.PracticeProblem{
		Slug:       rec.Question.TitleSlug,
		FrontendID: rec.Question.FrontendID,
		Title:      rec.Question.Title,
		TitleCN:    rec.Question.TranslatedTitle,
		Difficulty: normalizeDifficulty(rec.Question.Difficulty),
		Tags:       tags,
		PaidOnly:   rec.Question.IsPaidOnly,
	}, rec.Date, nil
}

// FetchProblemDetail fetches full Chinese statement, Go template, sample cases, and metaData.
func (c *LeetCodeClient) FetchProblemDetail(ctx context.Context, slug string) (*store.PracticeProblem, *store.PracticeContentCache, error) {
	const q = `query questionData($titleSlug: String!) {
		question(titleSlug: $titleSlug) {
			questionFrontendId
			title
			translatedTitle
			titleSlug
			difficulty
			isPaidOnly
			translatedContent
			content
			metaData
			exampleTestcases
			topicTags { name translatedName }
			codeSnippets { langSlug code }
		}
	}`
	var resp struct {
		Data struct {
			Question struct {
				FrontendID        string `json:"questionFrontendId"`
				Title             string `json:"title"`
				TranslatedTitle   string `json:"translatedTitle"`
				TitleSlug         string `json:"titleSlug"`
				Difficulty        string `json:"difficulty"`
				IsPaidOnly        bool   `json:"isPaidOnly"`
				TranslatedContent string `json:"translatedContent"`
				Content           string `json:"content"`
				MetaData          string `json:"metaData"`
				ExampleTestcases  string `json:"exampleTestcases"`
				TopicTags         []struct {
					Name           string `json:"name"`
					TranslatedName string `json:"translatedName"`
				} `json:"topicTags"`
				CodeSnippets []struct {
					LangSlug string `json:"langSlug"`
					Code     string `json:"code"`
				} `json:"codeSnippets"`
			} `json:"question"`
		} `json:"data"`
	}
	if err := c.doGraphQL(ctx, q, map[string]any{"titleSlug": slug}, &resp); err != nil {
		return nil, nil, err
	}
	qd := resp.Data.Question
	if qd.TitleSlug == "" {
		return nil, nil, fmt.Errorf("未找到题目 %s", slug)
	}
	tags := make([]string, 0, len(qd.TopicTags))
	for _, t := range qd.TopicTags {
		if t.TranslatedName != "" {
			tags = append(tags, t.TranslatedName)
		} else if t.Name != "" {
			tags = append(tags, t.Name)
		}
	}
	goCode := ""
	for _, sn := range qd.CodeSnippets {
		if sn.LangSlug == "golang" {
			goCode = sn.Code
			break
		}
	}
	bodyHTML := qd.TranslatedContent
	if bodyHTML == "" {
		bodyHTML = qd.Content
	}
	samples := ExtractSamplesFromLeetCode(bodyHTML, qd.ExampleTestcases, qd.MetaData)
	samplesRaw, _ := json.Marshal(samples)

	prob := &store.PracticeProblem{
		Slug:       qd.TitleSlug,
		FrontendID: qd.FrontendID,
		Title:      qd.Title,
		TitleCN:    qd.TranslatedTitle,
		Difficulty: qd.Difficulty,
		Tags:       tags,
		PaidOnly:   qd.IsPaidOnly,
		Meta:       qd.MetaData,
	}
	cache := &store.PracticeContentCache{
		Slug:         qd.TitleSlug,
		HTML:         bodyHTML,
		SamplesJSON:  string(samplesRaw),
		MetaJSON:     qd.MetaData,
		CodeTemplate: goCode,
		FetchedAt:    time.Now().UTC().Unix(),
	}
	return prob, cache, nil
}

// FetchProblemList fetches a page of problems from leetcode.cn and the total number of matches.
func (c *LeetCodeClient) FetchProblemList(ctx context.Context, limit, skip int, search string) ([]store.PracticeProblem, int, error) {
	const q = `query problemsetQuestionList($categorySlug: String, $limit: Int, $skip: Int, $filters: QuestionListFilterInput) {
		problemsetQuestionList(categorySlug: $categorySlug, limit: $limit, skip: $skip, filters: $filters) {
			total
			questions {
				frontendQuestionId
				title
				titleCn
				titleSlug
				difficulty
				paidOnly
				topicTags { name nameTranslated }
			}
		}
	}`
	filters := map[string]any{}
	if strings.TrimSpace(search) != "" {
		filters["searchKeywords"] = strings.TrimSpace(search)
	}
	var resp struct {
		Data struct {
			ProblemsetQuestionList struct {
				Total     int `json:"total"`
				Questions []struct {
					FrontendID string `json:"frontendQuestionId"`
					Title      string `json:"title"`
					TitleCN    string `json:"titleCn"`
					TitleSlug  string `json:"titleSlug"`
					Difficulty string `json:"difficulty"`
					PaidOnly   bool   `json:"paidOnly"`
					TopicTags  []struct {
						Name           string `json:"name"`
						NameTranslated string `json:"nameTranslated"`
					} `json:"topicTags"`
				} `json:"questions"`
			} `json:"problemsetQuestionList"`
		} `json:"data"`
	}
	if err := c.doGraphQL(ctx, q, map[string]any{
		"categorySlug": "",
		"limit":        limit,
		"skip":         skip,
		"filters":      filters,
	}, &resp); err != nil {
		return nil, 0, err
	}
	var out []store.PracticeProblem
	for _, q := range resp.Data.ProblemsetQuestionList.Questions {
		tags := make([]string, 0, len(q.TopicTags))
		for _, t := range q.TopicTags {
			if t.NameTranslated != "" {
				tags = append(tags, t.NameTranslated)
			} else if t.Name != "" {
				tags = append(tags, t.Name)
			}
		}
		out = append(out, store.PracticeProblem{
			Slug:       q.TitleSlug,
			FrontendID: q.FrontendID,
			Title:      q.Title,
			TitleCN:    q.TitleCN,
			Difficulty: normalizeDifficulty(q.Difficulty),
			Tags:       tags,
			PaidOnly:   q.PaidOnly,
		})
	}
	return out, resp.Data.ProblemsetQuestionList.Total, nil
}

// FetchCommunitySolutions fetches top Go-tagged community solution articles from leetcode.cn.
func (c *LeetCodeClient) FetchCommunitySolutions(ctx context.Context, slug string) ([]CommunitySolution, error) {
	const q = `query questionSolutionArticles($questionSlug: String!, $first: Int, $tagSlugs: [String!]) {
		questionSolutionArticles(questionSlug: $questionSlug, first: $first, tagSlugs: $tagSlugs, orderBy: MOST_UPVOTE) {
			edges {
				node {
					slug
					title
					summary
					author { username }
					upvoteCount
					tags { name nameTranslated }
				}
			}
		}
	}`
	var resp struct {
		Data struct {
			QuestionSolutionArticles struct {
				Edges []struct {
					Node struct {
						Slug        string `json:"slug"`
						Title       string `json:"title"`
						Summary     string `json:"summary"`
						UpvoteCount int    `json:"upvoteCount"`
						Author      struct {
							Username string `json:"username"`
						} `json:"author"`
						Tags []struct {
							Name           string `json:"name"`
							NameTranslated string `json:"nameTranslated"`
						} `json:"tags"`
					} `json:"node"`
				} `json:"edges"`
			} `json:"questionSolutionArticles"`
		} `json:"data"`
	}
	if err := c.doGraphQL(ctx, q, map[string]any{
		"questionSlug": slug,
		"first":        6,
		"tagSlugs":     []string{"golang"},
	}, &resp); err != nil {
		return nil, err
	}
	var out []CommunitySolution
	for _, e := range resp.Data.QuestionSolutionArticles.Edges {
		n := e.Node
		tags := make([]string, 0, len(n.Tags))
		for _, t := range n.Tags {
			if t.NameTranslated != "" {
				tags = append(tags, t.NameTranslated)
			} else if t.Name != "" {
				tags = append(tags, t.Name)
			}
		}
		out = append(out, CommunitySolution{
			Slug:    n.Slug,
			Title:   n.Title,
			Author:  n.Author.Username,
			Summary: n.Summary,
			Tags:    tags,
			Upvotes: n.UpvoteCount,
			URL:     fmt.Sprintf("https://leetcode.cn/problems/%s/solutions/%s/", slug, n.Slug),
		})
	}
	return out, nil
}

func normalizeDifficulty(d string) string {
	switch strings.ToUpper(strings.TrimSpace(d)) {
	case "EASY":
		return "Easy"
	case "HARD":
		return "Hard"
	default:
		return "Medium"
	}
}

var (
	htmlTagRe    = regexp.MustCompile(`<[^>]+>`)
	outputLineRe = regexp.MustCompile(`(?m)(?:输出|Output)\s*[:：]\s*(.+)`)
)

// ExtractSamplesFromLeetCode pairs exampleTestcases lines with "输出:" / "Output:" lines parsed from HTML.
func ExtractSamplesFromLeetCode(bodyHTML, exampleTestcases, metaJSON string) []TestCase {
	meta, _ := ParseMetaData(metaJSON)
	linesPerCase := 1
	if meta != nil {
		if meta.IsDesign() {
			linesPerCase = 2
		} else if len(meta.Params) > 0 {
			linesPerCase = len(meta.Params)
		}
	}
	var inLines []string
	for _, l := range strings.Split(strings.ReplaceAll(exampleTestcases, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(l); t != "" {
			inLines = append(inLines, t)
		}
	}
	plain := html.UnescapeString(htmlTagRe.ReplaceAllString(bodyHTML, ""))
	outMatches := outputLineRe.FindAllStringSubmatch(plain, -1)
	var outputs []string
	for _, m := range outMatches {
		if len(m) >= 2 {
			outputs = append(outputs, strings.TrimSpace(m[1]))
		}
	}

	var cases []TestCase
	for i, idx := 0, 1; i+linesPerCase <= len(inLines); i, idx = i+linesPerCase, idx+1 {
		exp := ""
		if idx-1 < len(outputs) {
			exp = outputs[idx-1]
		}
		cases = append(cases, TestCase{
			Name:     fmt.Sprintf("示例 %d", idx),
			Input:    strings.Join(inLines[i:i+linesPerCase], "\n"),
			Expected: exp,
		})
	}
	return cases
}
