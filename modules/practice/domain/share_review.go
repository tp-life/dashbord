// 混合分享的预检按原文件行号展示，写入时再转换为各类型的本地决定。这些值只在当前请求中存在。
package domain

import (
	"fmt"
	"strings"
)

// ShareParts 的分组顺序与同类项目在文件中的先后相同，保证原生导入保护点能指回用户选择的条目。
type ShareParts struct {
	Routes    []PublicRoute
	Materials []PublicMaterial
	Cards     []IncomingCard
	Exercises []Exercise
}

// Split 无参数，返回已经通过清单校验的各类正文。模板和内容库直接使用独立根版本，无需创建中间文件，无错误。
func (p SharePack) Split() ShareParts {
	var parts ShareParts
	for _, item := range p.Items {
		switch item.Kind {
		case "card":
			parts.Cards = append(parts.Cards, IncomingCard{PortableCard: *item.Card})
		case "exercise":
			parts.Exercises = append(parts.Exercises, *item.Exercise)
		case "material":
			parts.Materials = append(parts.Materials, *item.Material)
		case "route":
			parts.Routes = append(parts.Routes, *item.Route)
		}
	}
	return parts
}

// ShareReview 统一接收各类型的只读预检。两个摘要绑定合并候选的完整内容，随预览校验但不返回原始内部数据。
type ShareReview struct {
	Rows           []ShareRow `json:"rows"`
	Token          string     `json:"token"`
	CardDigest     string     `json:"-"`
	MaterialDigest string     `json:"-"`
}

// ShareMatches 提供分类比较所需的只读快照。仅同一学习工作区的应用层能够构造这些输入。
type ShareMatches struct {
	Cards     CardPreview
	Materials MaterialPackPreview
	Routes    []RouteMatch
	Exercises []PackRow
	Library   []LibraryEvent
	Subjects  []SubjectEdition
}

// Review 接收本地候选与目标牌组，返回每一项的判断和内容凭据。同名不证明同义，路线追加也不会沿用外来的知识点编号。
func (p SharePack) Review(m ShareMatches, deck string) ShareReview {
	out := ShareReview{CardDigest: m.Cards.Digest, MaterialDigest: m.Materials.Digest}
	known, titles := map[string]bool{}, map[[2]string]bool{}
	// remember 接收模板或内容库正文，无返回值。旧版本仍可追溯，不能因后续修订或归档将同一份文件重复写入。
	remember := func(i ShareItem) {
		known[i.Identified().Key] = true
		titles[[2]string{i.Kind, i.Title()}] = true
	}
	for _, e := range m.Library {
		if e.Action == "save" && !e.Private() && e.Content != nil {
			remember(ShareItem{Kind: "library", Library: e.Content})
		}
	}
	for _, e := range m.Subjects {
		remember(ShareItem{Kind: "subject", Subject: &e.Plan})
	}
	index := map[string]int{}
	for _, i := range p.Items {
		k := index[i.Kind]
		index[i.Kind]++
		r := ShareRow{Index: k, Key: i.Key, Kind: i.Kind, Title: i.Title(), Status: "new"}
		switch i.Kind {
		case "library", "subject":
			var err error
			if i.Library != nil {
				err = i.Library.Validate()
			} else {
				err = i.Subject.Validate()
			}
			switch {
			case err != nil:
				r.Status = "invalid"
				r.Detail = err.Error()
			case known[i.Key]:
				r.Status = "duplicate"
			case titles[[2]string{i.Kind, r.Title}]:
				r.Status = "conflict"
				r.Detail = "同名不同内容，只能保留独立副本"
			}
			remember(i)
		case "exercise":
			match := m.Exercises[k]
			r.Status, r.Detail = match.Status, match.Detail
		case "route":
			match := m.Routes[k]
			if match.Duplicate {
				r.Status = "duplicate"
				break
			}
			if match.SameName || len(match.Concepts) > 0 {
				r.Status = "conflict"
				r.Detail = "同名目标需改名或追加。同名知识点保持独立。" + strings.Join(match.Concepts, "、")
			}
			for _, t := range match.Targets {
				r.Targets = append(r.Targets, ShareTarget{ID: t.ID, Version: t.Version, Label: fmt.Sprintf("追加至 %s · %s · 原有 %d 步", t.Title, t.Subject, t.Count)})
			}
		case "material":
			match := m.Materials.Rows[k]
			r.Status, r.Detail = match.Status, match.Reason
			if r.Status == "seen" || r.Status == "invalid" {
				break
			}
			for _, t := range match.Matches {
				if t.Fill == "" && len(t.Extra) == 0 {
					continue
				}
				label := t.Title + " · " + t.Edition
				if t.Fill != "" {
					label += " · 补学科 " + t.Fill
				}
				if len(t.Extra) > 0 {
					label += " · 补标签 " + strings.Join(t.Extra, "、")
				}
				r.Targets = append(r.Targets, ShareTarget{ID: t.ID, Label: label})
			}
		case "card":
			if deck == "" {
				r.Status = "invalid"
				r.Detail = "请先选择接收牌组并重新预检，也可跳过卡片"
				break
			}
			match := m.Cards.Rows[k]
			r.Status, r.Detail = match.Status, match.Issue
			if r.Status == "seen" || r.Status == "invalid" {
				break
			}
			for _, t := range match.Matches {
				if len(t.Extra) > 0 {
					r.Targets = append(r.Targets, ShareTarget{ID: t.ID, Label: "相同问答，仅补标签 " + strings.Join(t.Extra, "、")})
				}
			}
		}
		out.Rows = append(out.Rows, r)
	}
	out.Token = ShareToken(p.Checksum, deck, out.Rows, out.CardDigest, out.MaterialDigest)
	return out
}

// ShareWrites 是逐行决定核对后的最小写集。路线接口要求每条原路线都有选择，其他类型仅传入明确选中的行。
type ShareWrites struct {
	Count      int
	Copies     []ShareItem
	Routes     []RouteChoice
	SaveRoutes bool
	Materials  []MaterialChoice
	Cards      []CardPick
	Exercises  []int
}

// Decide 接收同一份预览、用户的完整选择和确认凭据，返回写集或带原行号的错误。先验证所有选择，避免错误映射到其他类型。
func (v ShareReview) Decide(p SharePack, choices []ShareChoice, token string) (ShareWrites, error) {
	var out ShareWrites
	if v.Token != token || len(choices) != len(v.Rows) {
		return out, ExchangeIssue("文件、目标或本地内容已变化，请重新预检")
	}
	for n, r := range v.Rows {
		c, i := choices[n], p.Items[n]
		target, err := r.Decision(c)
		if err != nil {
			return out, ExchangeIssue(fmt.Sprintf("第 %d 项，%s", n+1, err))
		}
		if r.Kind == "route" {
			// 未重名的路线直接沿用公开标题。遇到同名时原生规则会拒绝覆盖，要求用户明确改名。
			if c.Mode == "copy" && strings.TrimSpace(c.Title) == "" {
				c.Title = i.Route.Title
			}
			mode := c.Mode
			if mode == "merge" {
				mode = "append"
			}
			out.Routes = append(out.Routes, RouteChoice{Key: i.Route.Key, Mode: mode, Title: c.Title, Target: target.ID, Version: target.Version})
		}
		if c.Mode == "skip" {
			continue
		}
		out.Count++
		switch r.Kind {
		case "card":
			out.Cards = append(out.Cards, CardPick{Index: r.Index, Target: target.ID})
		case "material":
			out.Materials = append(out.Materials, MaterialChoice{Index: r.Index, Target: target.ID})
		case "route":
			out.SaveRoutes = true
		case "exercise":
			out.Exercises = append(out.Exercises, r.Index)
		default:
			out.Copies = append(out.Copies, i)
		}
	}
	if out.Count == 0 {
		return out, ExchangeIssue("请至少选择一项可导入的内容")
	}
	return out, nil
}
