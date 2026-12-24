// Package eventx subscribes modules to typed bus events published by sibling modules (the event
// types and payload structs live in the publisher's contract package).
package eventx

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/events"
)

// Payload decodes ev.Payload into T. In-process publishers pass the contract struct itself; any
// other shape (a map from a JSON hop, a pointer) is converted through JSON.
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

// Subscribe registers subscriber's handler for eventType with the payload decoded as T. A nil bus
// is a no-op (standalone tests without a host).
func Subscribe[T any](bus *events.Bus, eventType, subscriber string, fn func(ctx context.Context, p T) (string, error)) {
	if bus == nil {
		return
	}
	bus.Subscribe(eventType, subscriber, func(ctx context.Context, ev events.Event) (string, error) {
		p, err := Payload[T](ev)
		if err != nil {
			return "", err
		}
		return fn(ctx, p)
	})
}
