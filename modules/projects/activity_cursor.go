// 活动分页只携带末条记录的稳定排序位置。游标属于可再生的界面状态，不能用作授权凭据，不落库、不参与同步或备份。
package projects

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const activityPageSize = 20

// activityPosition 沿用来源的时间降序、项目和事件标识升序。无日期的发布计划只有两个标识，笔记不传项目标识。
type activityPosition struct {
	Scope   string     `json:"scope"`
	At      *time.Time `json:"at,omitempty"`
	Project string     `json:"project,omitempty"`
	ID      string     `json:"id"`
}

// activityPage 保存本页已授权的条目及下一页起点。没有下一页时省略游标，避免把记录总数作为权限旁路。
type activityPage struct {
	Items []activityItem `json:"items"`
	Next  string         `json:"next,omitempty"`
	After []string       `json:"after,omitempty"`
}

// queryKey 接收 id（起点项目），返回范围与检索条件的摘要。编码失败返回空值，不能据此继续翻页。
// 只用于发现界面误用旧游标。每次查询仍要向来源核对当前权限、组归属和资料关联。
func (req activityRequest) queryKey(id string) string {
	req.Cursor = ""
	key := timelineHash([]any{"activity/v3", id, req})
	// HTTP 游标额外绑定本次读取身份，内部直接查询没有浏览器会话，仍按查询条件分页。
	if req.viewer != "" && key != "" {
		return projectWindowScope("activity/v3", id, req.viewer, key)
	}
	return key
}

// position 接收 id（入口项目），返回同一查询的起点或格式错误。拒绝跨来源、跨日期和不完整的排序位置。
// 使用原始时间精度，不能让浏览器先转换成毫秒，否则同一毫秒内的多条更新会跳过或反复出现。
func (req activityRequest) position(id string) (activityPosition, error) {
	var pos activityPosition
	if req.Cursor == "" {
		return pos, nil
	}
	invalid := errors.New("检索游标已失效，请从首页重新读取")
	if len(req.Cursor) > 4096 {
		return pos, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(req.Cursor)
	if err != nil || !decodeProjectMessage(raw, &pos) || pos.Scope == "" || pos.Scope != req.queryKey(id) ||
		pos.ID == "" || len(pos.ID) > 1024 || len(pos.Project) > 512 || strings.ContainsRune(pos.ID+pos.Project, 0) ||
		(req.Scope == "project" && req.Source != "note" && pos.Project != id) || (pos.Project == "") != (req.Source == "note") || (pos.At == nil) != (req.Source == "release") {
		return activityPosition{}, invalid
	}
	if pos.At != nil {
		stamp := pos.At.UTC()
		if stamp.IsZero() || req.From != nil && stamp.Before(*req.From) || req.To != nil && !stamp.Before(*req.To) {
			return activityPosition{}, invalid
		}
		pos.At = &stamp
	}
	return pos, nil
}

// page 接收 id（入口项目）和 hits（来源至多多读一项的结果），返回分页回执或游标编码错误。
// 下一页严格从最后一个已展示项目之后读取，探测条目须留给下一页。新增更近的事件不会平移这个位置。
func (req activityRequest) page(id string, hits []activityItem) (activityPage, error) {
	out := activityPage{Items: hits[:min(activityPageSize, len(hits))]}
	if len(out.Items) == 0 || !req.Merged && len(hits) <= activityPageSize {
		return out, nil
	}
	scope := req.queryKey(id)
	if scope == "" {
		return activityPage{}, errors.New("无法生成检索游标")
	}
	// 多来源归并时一个来源可能只展示了前几条。每条在原始精度下生成位置，避免跳到整页末尾漏掉剩余记录。
	// 不在浏览器重建时间戳，也不在游标中放入名称、搜索词、摘要或授权凭据。
	for i, item := range out.Items {
		if !req.Merged && i < len(out.Items)-1 {
			continue
		}
		raw, err := json.Marshal(activityPosition{Scope: scope, At: item.At, Project: item.Project, ID: item.ID})
		if err != nil {
			return activityPage{}, errors.New("无法生成检索游标")
		}
		cursor := base64.RawURLEncoding.EncodeToString(raw)
		if req.Merged {
			out.After = append(out.After, cursor)
		}
		if len(hits) > activityPageSize && i == len(out.Items)-1 {
			out.Next = cursor
		}
	}
	return out, nil
}

// compareTimedActivity 接收 a、b（有时间的两条活动），返回与游标一致的三向比较值，无错误。
// 同一毫秒多个项目完成时仍按项目、事件稳定排序，保证翻页不会跨过同时刻记录。
func compareTimedActivity(a, b activityItem) int {
	if n := b.At.Compare(*a.At); n != 0 {
		return n
	}
	if n := strings.Compare(a.Project, b.Project); n != 0 {
		return n
	}
	return strings.Compare(a.ID, b.ID)
}

// insertTimedActivity 接收 out（本页已排序候选）、pos（上页末项）与 item（带时间的当前事件），返回保留至多 21 项的新切片，无异常。
// 先排除已展示范围，再按完整时间和稳定标识二分去重，避免遍历大量本机来源时为整份历史分配结果集。
func insertTimedActivity(out []activityItem, pos activityPosition, item activityItem) []activityItem {
	anchor := activityItem{ID: pos.ID, Project: pos.Project, At: pos.At}
	if pos.At != nil && compareTimedActivity(item, anchor) <= 0 {
		return out
	}
	index, exists := slices.BinarySearchFunc(out, item, compareTimedActivity)
	if exists || index > activityPageSize {
		return out
	}
	out = slices.Insert(out, index, item)
	return out[:min(len(out), activityPageSize+1)]
}
