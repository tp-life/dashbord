// 学习侧的日程能力适配器。仅通过版本化消息交换不透明任务标识，独立部署时可完全关闭日程能力。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"github.com/tp-life/workbench/broker"
)

// 预览和确认分离，前者始终只读。调用者与提供者只共享协议，不共享可执行代码。
const (
	previewStudySlot = "schedule.preview_ref.v1"
	reserveStudySlot = "schedule.plan_ref.v1"
)

// studyCalendar 持有宿主能力总线，不持有日程模块、日历表或私有路由引用。
type studyCalendar struct{ bus *broker.Broker }

// Slots 接收上下文和匿名预约请求，返回空档或授权、能力、超时错误，无隐式写入。
func (c studyCalendar) Slots(ctx context.Context, in application.SlotRequest) (application.SlotReply, error) {
	return broker.Invoke[application.SlotRequest, application.SlotReply](ctx, c.bus, "practice", previewStudySlot, in)
}

// Book 接收上下文与用户确认的预约，返回已占时间块、改选建议或错误。重试复用同一任务号。
func (c studyCalendar) Book(ctx context.Context, in application.SlotRequest) (application.SlotReply, error) {
	return broker.Invoke[application.SlotRequest, application.SlotReply](ctx, c.bus, "practice", reserveStudySlot, in)
}

// handleStudyBooking 接收响应写入器及请求，无返回值。超时不能判断远端是否已提交，提示重新查询同一任务。
func (m *Module) handleStudyBooking(w http.ResponseWriter, r *http.Request) {
	var input application.Booking
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil {
		writeJSON(w, 400, map[string]string{"error": "请核对任务和时段"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := application.Arrange(ctx, m.Store, studyCalendar{m.Broker}, input, m.now())
	if err != nil {
		message := err.Error()
		switch {
		case capabilityUnavailable(err), errors.Is(err, broker.ErrCapabilityDenied):
			message = "日程能力未开启或没有权限，可继续使用学习计划"
		case errors.Is(err, context.DeadlineExceeded):
			message = "日程响应超时，请重新查看该任务的安排"
		}
		writeJSON(w, 409, map[string]string{"error": message})
		return
	}
	writeJSON(w, 200, result)
}
