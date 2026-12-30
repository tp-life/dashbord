// 计划与持续集成风险按项目和分类展开。每次只读取本机授权快照，翻页标识不携带标题或跨项目关系。
package projects

import (
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/attention"
)

const riskPageSize = 20

// 来源变化时只通知刷新，不能返回未经重新核对的历史页或当前首项。
var errRiskChanged = errors.New("风险证据已变化，请刷新风险汇总后重新展开")

// riskSelection 使用上一页最后一个对象作为锚点。全空选择只允许内部汇总使用，外部必须明确指定项目和分类。
type riskSelection struct {
	Project  string `json:"project"`
	Kind     string `json:"kind"`
	Workflow string `json:"workflow,omitempty"`
	After    string `json:"after,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// valid 无参数，返回请求是否限定到支持的单一分类，不抛错误。连续失败必须按当前工作流与整组版本读取。
func (s riskSelection) valid() bool {
	if strings.TrimSpace(s.Project) == "" || len(s.Project) > 256 || len(s.After) > 256 || strings.ContainsRune(s.Project+s.After, 0) {
		return false
	}
	// 旧客户端可以不传版本；新版先核对摘要格式，再在当前只读快照中比对内容。
	if s.Revision != "" {
		if len(s.Revision) != 64 {
			return false
		}
		if _, err := hex.DecodeString(s.Revision); err != nil {
			return false
		}
	}
	switch s.Kind {
	case "ci":
		if s.Revision == "" || s.Workflow == "" {
			return false
		}
		// 运行标识以十进制字符串传输，拒绝负号、前导零与超出平台标识范围的值。
		for _, raw := range []string{s.Workflow, s.After} {
			if raw == "" {
				continue
			}
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 || raw != strconv.FormatInt(n, 10) {
				return false
			}
		}
		return true
	case "task", "milestone", "upcoming", "dependency", "stalled", "override", "unresolved":
		return s.Workflow == ""
	}
	return false
}

// riskDetails 是单次查询的可见对象。下一位置只在确有更多结果时返回，不保存上一页内容。
type riskDetails struct {
	Items []attention.Evidence `json:"items"`
	Next  string               `json:"next,omitempty"`
}

// handleRiskDetails 接收 w（HTTP 响应）和 r（分类及锚点请求），无返回值。无效选择、读取失败分别按参数和仓储错误处理。
// 通过请求体传递定位信息，避免把设备关注的项目与任务标识写入地址。范围失效与空结果共用同一种回应。
func (m *Module) handleRiskDetails(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner := m.windowReader(r)
	var selection riskSelection
	if !decodeProjectRequest(w, r, &selection) {
		return
	}
	if owner == "" || owner != m.windowReader(r) {
		writeErr(w, http.StatusConflict, errRiskChanged)
		return
	}
	if !selection.valid() {
		writeErr(w, http.StatusBadRequest, errors.New("请核对项目、风险类别和来源版本"))
		return
	}
	var items []attention.Evidence
	var err error
	if selection.Kind == "ci" {
		items, err = m.readFailureDetails(r.Context(), selection)
	} else {
		items, err = m.st.readPlanRisks(r.Context(), time.Now().In(m.Loc), selection)
	}
	if errors.Is(err, errRiskChanged) || r.Context().Err() != nil || owner != m.windowReader(r) {
		writeErr(w, http.StatusConflict, errRiskChanged)
		return
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	page := riskDetails{Items: items}
	if len(items) > riskPageSize {
		page.Items = items[:riskPageSize]
		page.Next = page.Items[riskPageSize-1].Target
	}
	writeJSON(w, http.StatusOK, page)
}
