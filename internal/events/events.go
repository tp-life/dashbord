// Package events is an in-process event bus that links modules without coupling them: a module
// publishes what happened (e.g. "Headscale installed"), other modules subscribe and react.
//
// Delivery is asynchronous, one goroutine per handler with a timeout; a failing or slow subscriber
// never affects the publisher or other subscribers. Every delivery is recorded in a bounded log so
// the UI can show why an integration changed something.
package events

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

// Event types. Payload types are declared below so publishers and subscribers share one contract.
const (
	TypeHeadscaleInstalled = "headscale.installed"
	TypeNodeDeployed       = "node.deployed"
	TypeConnectorStatus    = "connector.status"
)

// HeadscaleInstalled is published by the deploy module after a successful Headscale install.
type HeadscaleInstalled struct {
	HostID         string `json:"host_id"`
	HostName       string `json:"host_name"`
	Domain         string `json:"domain"`
	ServerURL      string `json:"server_url"`
	MagicDNSSuffix string `json:"magic_dns_suffix,omitempty"`
}

// NodeDeployed is published after a self-hosted proxy node was installed on a host.
type NodeDeployed struct {
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	ShareLink string `json:"-"` // contains credentials; never logged or serialized
}

// ConnectorStatus is published when a connector's health state changes.
type ConnectorStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// Event is one published occurrence.
type Event struct {
	Type    string    `json:"type"`
	Source  string    `json:"source"`
	Summary string    `json:"summary"`
	Data    any       `json:"-"`
	At      time.Time `json:"at"`
}

// Handler reacts to an event. The returned message (or error) is recorded in the delivery log.
type Handler func(ctx context.Context, ev Event) (string, error)

// Delivery is one handler invocation recorded in the log.
type Delivery struct {
	At         time.Time `json:"at"`
	Type       string    `json:"type"`
	Source     string    `json:"source"`
	Summary    string    `json:"summary"`
	Subscriber string    `json:"subscriber"`
	OK         bool      `json:"ok"`
	Message    string    `json:"message"`
	Duration   string    `json:"duration"`
}

type subscription struct {
	name    string
	handler Handler
}

const (
	maxLog         = 200
	handlerTimeout = 2 * time.Minute
)

// Bus is safe for concurrent use. The zero value is not usable; call New.
type Bus struct {
	mu   sync.RWMutex
	subs map[string][]subscription
	log  []Delivery
	wg   sync.WaitGroup
}

// New returns an empty bus.
func New() *Bus { return &Bus{subs: map[string][]subscription{}} }

// Subscribe registers handler for eventType under a human-readable subscriber name.
func (b *Bus) Subscribe(eventType, subscriber string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[eventType] = append(b.subs[eventType], subscription{name: subscriber, handler: h})
}

// Publish delivers ev to every subscriber of ev.Type asynchronously and returns immediately.
func (b *Bus) Publish(ev Event) {
	if b == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	b.mu.RLock()
	subs := append([]subscription(nil), b.subs[ev.Type]...)
	b.mu.RUnlock()
	for _, s := range subs {
		b.wg.Add(1)
		go b.deliver(ev, s)
	}
}

func (b *Bus) deliver(ev Event, s subscription) {
	defer b.wg.Done()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	defer cancel()

	var msg string
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("订阅方异常: %v", r)
			}
		}()
		msg, err = s.handler(ctx, ev)
	}()

	d := Delivery{At: start, Type: ev.Type, Source: ev.Source, Summary: ev.Summary, Subscriber: s.name, OK: err == nil, Message: msg, Duration: time.Since(start).Round(time.Millisecond).String()}
	if err != nil {
		d.Message = err.Error()
		log.Printf("[events] %s -> %s 失败: %v", ev.Type, s.name, err)
	}
	b.mu.Lock()
	b.log = append(b.log, d)
	if len(b.log) > maxLog {
		b.log = append([]Delivery(nil), b.log[len(b.log)-maxLog:]...)
	}
	b.mu.Unlock()
}

// Log returns recorded deliveries, newest first.
func (b *Bus) Log() []Delivery {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Delivery, len(b.log))
	for i, d := range b.log {
		out[len(b.log)-1-i] = d
	}
	return out
}

// Wait blocks until all in-flight deliveries finish (used by tests and shutdown).
func (b *Bus) Wait() { b.wg.Wait() }
