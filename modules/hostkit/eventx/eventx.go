// Package eventx 仅负责事件传输和消息转换，订阅方自行定义需要的字段和来源。
package eventx

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/events"
)

// Payload 将 ev（events.Event）转换为消费方的消息 T，返回解析结果与编码错误。
// 同型载荷可以直接读取，其他载荷按 JSON 字段映射，避免共享业务类型。
func Payload[T any](ev events.Event) (T, error) {
	switch p := ev.Payload.(type) {
	case T:
		return p, nil
	case *T:
		if p != nil {
			return *p, nil
		}
	}
	var out T
	raw, err := json.Marshal(ev.Payload)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

// Subscribe 接收 bus（*events.Bus）、事件名、订阅方（string）和处理函数 fn，兼容无需筛选来源的通知。
// 无返回值。未装配总线时跳过，解析或处理错误返回给总线。
func Subscribe[T any](bus *events.Bus, eventType, subscriber string, fn func(context.Context, T) (string, error)) {
	subscribe(bus, eventType, subscriber, "", fn)
}

// SubscribeFrom 接收 bus（*events.Bus）、事件名、订阅方、预期来源（string）和处理函数 fn。
// 不匹配或空来源均不执行处理，无返回值。来源匹配只能防止误投，不能代替宿主对发布者的授权。
func SubscribeFrom[T any](bus *events.Bus, eventType, subscriber, source string, fn func(context.Context, T) (string, error)) {
	if source != "" {
		subscribe(bus, eventType, subscriber, source, fn)
	}
}

// subscribe 按事件名、订阅方和来源（string）向 bus（*events.Bus）登记 fn（消息处理函数），无返回值。
// 没有总线时安全跳过。旧订阅以空来源接收全部通知，新订阅先检查来源再解析消息。
func subscribe[T any](bus *events.Bus, eventType, subscriber, source string, fn func(context.Context, T) (string, error)) {
	if bus == nil {
		return
	}
	// 接收 ctx（context.Context）和 ev（events.Event），返回订阅回执、解码或处理错误，忽略其他来源。
	bus.Subscribe(eventType, subscriber, func(ctx context.Context, ev events.Event) (string, error) {
		if source != "" && ev.Source != source {
			return "", nil
		}
		p, err := Payload[T](ev)
		if err != nil {
			return "", err
		}
		return fn(ctx, p)
	})
}
