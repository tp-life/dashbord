// 项目归属是项目上的弱引用。人工改变归属需要核对目标，远端消息乱序时允许暂时保留不可解析的原标识。
package organization

// Availability 只描述当前项目库对一个组标识的认识。没有收到组与已确认永久清理具有不同的恢复语义。
type Availability string

const (
	Unassigned  Availability = "unassigned"
	Available   Availability = "active"
	Dissolved   Availability = "dissolved"
	Unavailable Availability = "missing"
	Retired     Availability = "retired"
)

// MembershipTarget 是本次人工选择的候选值。名称用于对照，业务身份始终以稳定标识为准。
type MembershipTarget struct {
	ID     string       `json:"id"`
	Name   string       `json:"name,omitempty"`
	Status Availability `json:"status"`
}

// CanSelect 根据 current（项目当前组标识）判断是否允许选择该候选，返回布尔值，无异常。
// 历史悬空引用可以原样保留，主动清空也不依赖原组存在。改到其他组必须确认新组仍允许接收项目。
func (t MembershipTarget) CanSelect(current string) bool {
	if t.ID == "" {
		return t.Status == Unassigned
	}
	return t.ID == current || t.Status == Available
}
