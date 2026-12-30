// 跨题错因视图由学习模块本身的证据、算法作答和专项训练重建。分组只用于选题，不追加成绩、同步实体或备份副本。
package domain

import (
	"cmp"
	"errors"
	"slices"
)

// MistakeEntry 保存单次失败的只读定位。算法使用题目标识，专项使用题根与确切版本，不向错题本传输代码、答案或解析。
type MistakeEntry struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`
	Question    string      `json:"question"`
	Version     string      `json:"version,omitempty"`
	Prompt      string      `json:"prompt,omitempty"`
	At          int64       `json:"at"`
	State       string      `json:"state"`
	Resolution  string      `json:"resolution,omitempty"`
	ResolvedAt  int64       `json:"resolved_at,omitempty"`
	Attribution Attribution `json:"attribution"`
}

// MistakeGroup 按稳定知识点、使用场景与单项分类聚合。同一次作答可见于多个分组，每一组内仅引用一次。
type MistakeGroup struct {
	Concept   string   `json:"concept"`
	Scene     string   `json:"scene"`
	Cause     string   `json:"cause"`
	First     int64    `json:"first"`
	Last      int64    `json:"last"`
	Questions int      `json:"questions"`
	Open      int      `json:"open"`
	History   []string `json:"history"`
}

// MistakeIndex 以来源和作答号共同寻址，避免不同类型记录共用一个操作号时互相覆盖。
type MistakeIndex struct {
	Entries    map[string]MistakeEntry `json:"entries"`
	Groups     []MistakeGroup          `json:"groups"`
	Incomplete bool                    `json:"incomplete"`
}

// GroupMistakes 接收同一快照中的算法错题 items、已重放复核的专项 board、证据 history 和 UTC 秒 now。
// 返回确定排序的跨题索引，无存储错误。未关联作答单列，不按题名、题库标签或其他失败推测归属。
func GroupMistakes(items []*Mistake, board DrillBoard, history []Evidence, now int64) MistakeIndex {
	index := MistakeIndex{Entries: map[string]MistakeEntry{}, Groups: []MistakeGroup{}, Incomplete: board.Incomplete}
	links := map[string]map[[2]string]bool{}
	for _, c := range EvidenceCases(history) {
		e := c.Entry
		if e.Kind != "code" || e.At > now || c.Status == "withdrawn" || c.Status == "incomplete" {
			continue
		}
		if links[e.Ref] == nil {
			links[e.Ref] = map[[2]string]bool{}
		}
		// 两设备可能分别关联同一次失败，同一知识点和场景下只出现一次。
		links[e.Ref][[2]string{e.Concept, e.Scene}] = true
	}
	buckets := map[[3]string][]string{}
	// add 接收单次失败 row 和经核对的归属 concept、scene，按所有确认分类建立引用，无返回值或错误。
	add := func(row MistakeEntry, concept, scene string) {
		key := row.Kind + ":" + row.ID
		index.Entries[key] = row
		kinds := row.Attribution.Kinds
		if len(kinds) == 0 {
			kinds = []string{""}
		}
		for _, kind := range kinds {
			k := [3]string{concept, scene, kind}
			buckets[k] = append(buckets[k], key)
		}
	}
	for _, item := range items {
		for _, issue := range item.replayFailures() {
			f := issue.fact
			row := MistakeEntry{ID: f.ID, Kind: "code", Question: f.Slug, At: f.At, State: issue.state, Resolution: issue.resolution, Attribution: f.Assessment.CurrentCauses()}
			if f.Assessment != nil && f.Assessment.Run != nil {
				row.Version = f.Assessment.Run.Version
			}
			if len(links[f.ID]) == 0 {
				add(row, "", "")
			}
			for link := range links[f.ID] {
				add(row, link[0], link[1])
			}
		}
	}
	finished, active := board.retryProgress()
	for _, s := range board.Attempts {
		if !finished[s.ID] || s.Diagnostic || s.At > now || s.Status != "failed" && s.Status != "assisted" {
			continue
		}
		state := "待独立复测"
		switch {
		case s.Resolved:
			state = "已解决"
		case active[s.ID]:
			state = "补弱中"
		case len(s.Attribution.Kinds) == 0:
			state = "待分析"
		}
		add(MistakeEntry{ID: s.ID, Kind: s.EvidenceKind(), Question: s.Question.Root, Version: s.Question.ID,
			Prompt: brief(s.Question.Prompt, 90), At: s.At, State: state, Resolution: s.Resolution, ResolvedAt: s.ResolvedAt, Attribution: s.Attribution}, s.Concept, s.Scene)
	}
	for key, rows := range buckets {
		// 比较两个引用的作答时间，同秒以稳定标识定序，返回排序符号，无错误。
		slices.SortFunc(rows, func(a, b string) int {
			return cmp.Or(cmp.Compare(index.Entries[b].At, index.Entries[a].At), cmp.Compare(a, b))
		})
		group := MistakeGroup{Concept: key[0], Scene: key[1], Cause: key[2], History: rows, First: index.Entries[rows[len(rows)-1]].At, Last: index.Entries[rows[0]].At}
		questions := map[[2]string]bool{}
		for _, id := range rows {
			row := index.Entries[id]
			source := "drill"
			if row.Kind == "code" {
				source = "code"
			}
			questions[[2]string{source, row.Question}] = true
			if row.State != "已解决" {
				group.Open++
			}
		}
		group.Questions = len(questions)
		index.Groups = append(index.Groups, group)
	}
	// 比较两组的未解决次数与最近时间，优先呈现反复出现的困难。同分按完整分组键排序，无错误。
	slices.SortFunc(index.Groups, func(a, b MistakeGroup) int {
		return cmp.Or(cmp.Compare(b.Open, a.Open), cmp.Compare(b.Last, a.Last), cmp.Compare(a.Concept, b.Concept), cmp.Compare(a.Scene, b.Scene), cmp.Compare(a.Cause, b.Cause))
	})
	return index
}

// retryProgress 无参数，返回已交卷作答和正在复测的原始作答号集合。只扫描重放成功的分支，无存储错误。
func (board DrillBoard) retryProgress() (map[string]bool, map[string]bool) {
	// 未交卷与诊断作答不开放复盘，分叉前共享的记录按作答号去重。正在复测的失败保留原题入口。
	finished, active := map[string]bool{}, map[string]bool{}
	for _, session := range board.Sessions {
		if session.Current == nil {
			for _, id := range session.Results {
				finished[id] = true
			}
		} else if session.Set != nil && session.Set.Mode == "retest" {
			// 整卷交付前，已经回答的前几题仍在同一场复测中，不可提前另开试卷或推断成绩。
			for _, id := range session.Set.Retry {
				active[id] = true
			}
		}
	}
	return finished, active
}

// CheckRetryGroup 接收开卷意图 cmd 和用户核对的错因 cause，返回无效操作或过时选题错误。
// 复核和更正可能来自其他设备，必须在写事务内重查。若一题失效则拒绝整卷，避免悄悄更换用户确认的训练内容。
func (board DrillBoard) CheckRetryGroup(cmd DrillCommand, cause string) error {
	return board.CheckRetest(cmd, &cause)
}

// CheckRetest 接收开卷命令 cmd 与可选错因 cause，返回最新资格核对错误。单题、变式和批量复测都在写入前检查。
// 有明确分组时知识点与错因须完全一致。自由复测允许旧知识点失效后脱离该知识点，但不能转赠给另一个知识点。
func (board DrillBoard) CheckRetest(cmd DrillCommand, cause *string) error {
	set := cmd.Set
	if board.Incomplete || cmd.Action != "start" || set == nil || set.Mode != "retest" || len(set.Items) == 0 || len(set.Items) != len(set.Retry) || cause != nil && !validKinds(*cause, nil) {
		return errors.New("请等待同步并重新核对复测分组")
	}
	finished, active := board.retryProgress()
	for i, id := range set.Retry {
		s := board.Attempts[id]
		if !retryable(s, finished, active) ||
			s.Question.ID != set.Items[i] || set.Scene != s.Scene ||
			(set.Concept != "" || cause != nil) && set.Concept != s.Concept ||
			cause != nil && !slices.Contains(s.causeGroups(), *cause) {
			return errors.New("错因、场景或复测进度已变化，请返回错题本重新核对")
		}
	}
	return nil
}
