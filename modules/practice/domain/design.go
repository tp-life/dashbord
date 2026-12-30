// 系统设计自练以一次确认的推演为聚合。历史保留原始假设与公式版本，允许待补，不接受客户端声称的压测成绩。
package domain

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// DesignReview 表示一次独立的系统设计复盘。主题用于历史列表，其余字段是可供重建、比较的同一版输入。
type DesignReview struct {
	ID    string     `json:"id"`
	Topic string     `json:"topic"`
	Plan  DesignPlan `json:"plan"`
}

// DesignPlan 的首版固定请求数为每天、单次写入为 KiB、保留期为天、单价为元每 GiB 月。
// 修改公式或计量口径必须新增版本，避免在回看时改变旧推演的含义。
type DesignPlan struct {
	Version   int                    `json:"version"`
	Notes     map[string]string      `json:"notes"`
	Inputs    map[string]float64     `json:"inputs"`
	Diagram   string                 `json:"diagram"`
	Positions map[string]DesignPoint `json:"positions"`
}

// DesignPoint 是画布逻辑坐标，不依赖保存时的屏幕像素密度。
type DesignPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// 参数缺失与零值严格区分，读比例与缓存命中率允许为零。限制量级与整数项，避免异常值影响其他场景。
var designLimits = map[string]struct {
	min, max float64
	whole    bool
}{
	"daily": {1, 1e15, true}, "peak": {1, 10000, false}, "read": {0, 100, false}, "hit": {0, 100, false},
	"kib": {0.000001, 1e9, false}, "days": {1, 36500, true}, "copies": {1, 100, true}, "price": {0, 1e6, false}, "budget": {1, 1e12, false},
}
var designNotes = map[string]bool{"scope": true, "source": true, "api": true, "domain": true, "aggregate": true, "events": true, "risk": true, "surge": true, "outage": true, "decision": true}
var designNodeID = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{0,23}$")

// Validate 无参数，返回首个不符合输入约束的错误。图文只作学习资料保存，不能嵌入外部链接预览、执行脚本或指定服务调用。
func (d DesignReview) Validate() error {
	p := d.Plan
	if !studyRecordUUID.MatchString(d.ID) || strings.TrimSpace(d.Topic) == "" || utf8.RuneCountInString(d.Topic) > 100 || strings.ContainsAny(d.Topic, "\r\n\x00") || p.Version != 1 {
		return errors.New("请核对推演编号、主题和版本")
	}
	if p.Notes == nil || p.Inputs == nil || p.Positions == nil || strings.TrimSpace(p.Notes["scope"]) == "" || utf8.RuneCountInString(p.Diagram) > 4000 || strings.ContainsRune(p.Diagram, 0) || len(p.Positions) > 16 {
		return errors.New("请填写需求范围，图文应在长度限制内")
	}
	for k, s := range p.Notes {
		if !designNotes[k] || utf8.RuneCountInString(s) > 2000 || strings.ContainsRune(s, 0) {
			return errors.New("请核对阶段笔记，每项最多 2000 字")
		}
	}
	for k, v := range p.Inputs {
		r, ok := designLimits[k]
		if !ok || math.IsNaN(v) || v < r.min || v > r.max || r.whole && v != math.Trunc(v) {
			return errors.New("估算参数超出范围，请检查数量、比例和单位")
		}
	}
	for id, pos := range p.Positions {
		if !designNodeID.MatchString(id) || pos.X < 65 || pos.X > 655 || pos.Y < 25 || pos.Y > 415 {
			return errors.New("画板节点超出范围，请重新排版")
		}
	}
	return nil
}
