// 项目关系包定义项目内部有向关联的逐端点版本，不依赖任务、需求或同步协议。
package relation

import (
	"errors"
	"strings"
)

// Links 的身份是来源与目标的有序标识对，来源由所属聚合确定。奇数版本表示已关联，偶数表示已移除。
// 同一版本只能执行相反操作，因此离线两端的同一次添加或移除得到完全相同的后继。
type Links map[string]uint32

// Validate 无参数，返回无效关联或版本错误。历史移除项仍参与合并，避免离线旧副本复活关系。
func (links Links) Validate() error {
	for id, revision := range links {
		if id == "" || strings.TrimSpace(id) != id || len(id) > 256 || revision == 0 {
			return errors.New("关联标识或版本无效")
		}
	}
	return nil
}

// Change 接收 id（任务标识）与 selected（期望关系），返回是否实际改变及版本错误。
// 调用者持有独立副本，重复确认不递增版本。超过可表达范围时停止，禁止溢出后复用旧版本。
func (links Links) Change(id string, selected bool) (bool, error) {
	if links == nil || id == "" || strings.TrimSpace(id) != id || len(id) > 256 {
		return false, errors.New("关联标识无效")
	}
	if (links[id]%2 == 1) == selected {
		return false, nil
	}
	if links[id] == ^uint32(0) {
		return false, errors.New("关联版本已耗尽")
	}
	links[id]++
	return true, nil
}

// Merge 接收 other（另一端已校验的关系），返回逐任务取最新版本的独立副本，无异常。
// 只比较同一对端点，避免某个任务的取消关联覆盖另一台设备新增的其他任务。
func (links Links) Merge(other Links) Links {
	out := make(Links, len(links))
	for id, version := range links {
		out[id] = version
	}
	for id, version := range other {
		out[id] = max(out[id], version)
	}
	return out
}

// SameSelection 接收 other（另一端版本表），返回当前有效目标集合是否相同，无错误。重试无需提交原删除历史。
func (links Links) SameSelection(other Links) bool {
	for _, pair := range [][2]Links{{links, other}, {other, links}} {
		for key, v := range pair[0] {
			if v%2 != pair[1][key]%2 {
				return false
			}
		}
	}
	return true
}

// Restore 接收 snapshot（期望的历史关系），返回保留版本历史的恢复结果或版本耗尽错误。
// 本机新增而快照没有的关联必须显式移除，不能仅删除键。整个副本成功后才能提交，失败不改原集合。
func (links Links) Restore(snapshot Links) (Links, error) {
	out := links.Merge(snapshot)
	for id := range out {
		if _, err := out.Change(id, snapshot[id]%2 == 1); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Select 接收 ids（用户确认的完整任务标识列表），返回独立的关系副本、新增端点及格式或版本错误。
// 缺省集合与显式清空含义不同。只有新增端点需要检查任务是否可见，保留旧关系不会强迫补齐尚未同步的任务。
func (links Links) Select(ids []string) (Links, []string, error) {
	if ids == nil {
		return nil, nil, errors.New("请提供关联任务列表")
	}
	out := links.Merge(nil)
	selected := make(map[string]bool, len(ids))
	var added []string
	for _, id := range ids {
		if selected[id] {
			return nil, nil, errors.New("关联任务重复")
		}
		selected[id] = true
		changed, err := out.Change(id, true)
		if err != nil {
			return nil, nil, err
		}
		if changed {
			added = append(added, id)
		}
	}
	for id := range links {
		if !selected[id] {
			if _, err := out.Change(id, false); err != nil {
				return nil, nil, err
			}
		}
	}
	return out, added, nil
}
