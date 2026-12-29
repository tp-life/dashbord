// 托管连接器主动交给宿主的消息仅包含本机待登记键和已触发的公开通知，无需保持浏览器在线。
package main

import (
	"context"
	"encoding/json"
	"github.com/tp-life/workbench/events"
	"time"
)

// pendingChange 是同步通知的本地版本号，确认旧版本不能清掉最新编辑。
type pendingChange struct {
	Version string `json:"version"`
	Deleted bool   `json:"deleted"`
}

// alertMessage 仅允许发送固定类型事件。连接器不能替宿主选择其他模块或任意跳转地址。
type alertMessage struct {
	ID, Title, Ref, Detail string
	RuleID                 string `json:"rule_id"`
	RuleVersion            uint64 `json:"rule_version"`
	ActualSource           string `json:"actual_source"`
	Kind, Value            string
	At                     time.Time
}

// Start 无参数，无返回值。仅在内核启用此适配器时启动单个工作协程，并发启动不重复订阅。
func (a *externalReads) Start() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil || a.bus == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stop = cancel
	a.done = make(chan struct{})
	// 无参循环串行处理同步和提醒。每次最多等待四秒，失败保留连接器待办，下一轮再试，无返回值。
	go func() {
		defer close(a.done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		sent := map[string]bool{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if a.enabled() {
					a.deliver(ctx, sent)
				}
			}
		}
	}()
}

// Stop 无参数，无返回值。等待进行中的代理请求取消，避免停用后残留轮询。
func (a *externalReads) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		a.stop()
		<-a.done
		a.stop = nil
	}
}

// deliver 输入父上下文和本进程已发布标识集合，无返回值。先执行再确认；确认失败时同一进程内不重复发出。
func (a *externalReads) deliver(parent context.Context, sent map[string]bool) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	var batch struct {
		Reserve bool
		Pending map[string]pendingChange
		Alerts  []alertMessage
	}
	path := "/x/" + a.ID() + "/delivery/v1"
	if a.request(ctx, "GET", path, nil, &batch) != nil {
		return
	}
	ack := map[string]pendingChange{}
	for _, deleted := range []bool{false, true} {
		var keys []string
		for k, v := range batch.Pending {
			if v.Deleted == deleted && len(keys) < 500 {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			continue
		}
		body, _ := json.Marshal(map[string]any{"keys": keys, "deleted": deleted})
		var result struct{ Recorded int }
		if a.request(ctx, "POST", "/connectors/dynamic/"+a.ID()+"/sync-notify", body, &result) == nil && result.Recorded == len(keys) {
			for _, k := range keys {
				ack[k] = batch.Pending[k]
			}
		}
	}
	// 同步登记已成功时，通知仍然打开的笔记与反向引用视图重新解析弱引用。
	if len(ack) > 0 {
		a.bus.Publish(events.Event{Type: "market.changed", Source: a.ID()})
	}
	// 新版连接器先在独立短事务中登记发布权。崩溃后不自动重复投递结果未知的动作。
	reserved := map[string]bool{}
	if batch.Reserve && len(batch.Alerts) > 0 {
		var keys []string
		for _, msg := range batch.Alerts {
			if len(msg.ID) == 32 {
				keys = append(keys, msg.ID)
			}
		}
		raw, _ := json.Marshal(keys)
		var reply struct{ IDs []string }
		if a.request(ctx, "POST", path+"/reserve", raw, &reply) == nil {
			for _, id := range reply.IDs {
				reserved[id] = true
			}
		}
	}
	var ids []string
	active := map[string]bool{}
	for _, msg := range batch.Alerts {
		if batch.Reserve && !reserved[msg.ID] || len(msg.Kind) > 48 || len(msg.Value) > 64 || len(msg.RuleID) > 64 || len(msg.ActualSource) > 64 || len(msg.ID) != 32 || len(msg.Ref) > 64 || len(msg.Title) > 512 || len(msg.Detail) > 1024 {
			continue
		}
		active[msg.ID] = true
		if !sent[msg.ID] && ctx.Err() == nil {
			payload := map[string]any{"event_id": msg.ID, "dedup_key": msg.ID, "rule_id": msg.RuleID, "rule_version": msg.RuleVersion, "ref": msg.Ref, "kind": msg.Kind, "occurred_at": msg.At, "quote_at": msg.At, "actual_source": msg.ActualSource, "value": msg.Value, "unit": "price", "quality": "valid"}
			// 区分监控状态变化与规则触发。状态事件经同一个策略出口通知，不进入既有价格工作流。
			eventType := "market.alert"
			if msg.Kind == "interrupted" || msg.Kind == "recovered" {
				eventType = "market.source.v1"
				payload["quality"] = msg.Kind
				delete(payload, "value")
				delete(payload, "unit")
				delete(payload, "quote_at")
			}
			a.bus.Publish(events.Event{Type: eventType, Payload: payload, Source: a.ID(), Summary: msg.Title, Detail: msg.Detail, Link: &events.Link{Module: "market", Ref: msg.Ref}, Severity: "warn", At: msg.At, Persist: true})
			sent[msg.ID] = true
		}
		if sent[msg.ID] {
			ids = append(ids, msg.ID)
		}
	}
	for k := range sent {
		if !active[k] {
			delete(sent, k)
		}
	}
	if len(ids)+len(ack) > 0 {
		body, _ := json.Marshal(map[string]any{"pending": ack, "alerts": ids})
		var result struct{ OK bool }
		_ = a.request(ctx, "POST", path, body, &result)
	}
}

// reportV1 输入已领取事件标识和动作结果字典，无返回值。只重试幂等结果，不重新发布事件，超时后由界面保留未知。
// 独立短上下文允许原动作超时后提交其终态。每次回传均检查连接器是否仍被信任且启用。
func (a *externalReads) reportV1(id string, states map[string]string) {
	if len(id) != 32 || len(states) == 0 || !a.enabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	at := time.Now().UTC()
	var batch []map[string]any
	for action, status := range states {
		batch = append(batch, map[string]any{"event_id": id, "at": at, "action": action, "status": status})
		if len(batch) == 256 {
			break
		}
	}
	raw, _ := json.Marshal(batch)
	for attempt := 0; attempt < 2; attempt++ {
		var reply struct{ OK bool }
		if a.request(ctx, "POST", "/x/"+a.ID()+"/delivery/v1/results", raw, &reply) == nil && reply.OK {
			return
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
}
