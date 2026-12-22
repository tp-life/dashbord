package broker

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tp-life/workbench/module"
)

func TestFourGateSecurityAndCycleGuard(t *testing.T) {
	enabled := map[string]bool{
		"notes":         true,
		"deploy":        true,
		"rss":           true,
		"demo-plugin":   true,
	}
	allowPriv := true
	b := New(
		func(id string) bool { return enabled[id] },
		func() bool { return allowPriv },
		func(hostCap string) error {
			if hostCap == "blocked_cap" {
				return errors.New("host cap unavailable")
			}
			return nil
		},
	)

	if err := b.Provide("notes", module.CapabilitySpec{
		ID:         "notes.append.v1",
		Title:      "追加笔记",
		Effect:     "write",
		Visibility: "public",
	}, func(_ context.Context, _ Caller, input json.RawMessage) (any, error) {
		return map[string]any{"echo": string(input)}, nil
	}); err != nil {
		t.Fatalf("Provide notes.append.v1: %v", err)
	}

	if err := b.Provide("deploy", module.CapabilitySpec{
		ID:         "deploy.ensure_caddy.v1",
		Title:      "安装 Caddy",
		Effect:     "privileged",
		Visibility: "compiled_only",
	}, func(_ context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("Provide deploy.ensure_caddy.v1: %v", err)
	}

	// Gate 3: Sandboxed plugin without cap:notes.append.v1 grant must be rejected.
	_, err := b.Call(context.Background(), Caller{
		ID:     "demo-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"storage"},
	}, "notes.append.v1", json.RawMessage(`{"text":"hi"}`))
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected ErrCapabilityDenied without cap grant, got %v", err)
	}

	// Gate 3 pass: Plugin with explicit cap:notes.append.v1 succeeds and increments telemetry.
	_, err = b.Call(context.Background(), Caller{
		ID:     "demo-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:notes.append.v1"},
	}, "notes.append.v1", json.RawMessage(`{"text":"hi"}`))
	if err != nil {
		t.Fatalf("expected plugin call with grant to pass, got %v", err)
	}

	// Gate 2: Plugin even with cap:* cannot invoke compiled_only capability.
	_, err = b.Call(context.Background(), Caller{
		ID:     "demo-plugin",
		Kind:   module.KindPlugin,
		Grants: []string{"cap:deploy.ensure_caddy.v1", "cap:*"},
	}, "deploy.ensure_caddy.v1", json.RawMessage(`{}`))
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected compiled_only capability to block plugin caller, got %v", err)
	}

	// Gate 4: Privileged capability blocked when server profile disallows exec.
	allowPriv = false
	_, err = b.Call(context.Background(), builtinCaller("rss"), "deploy.ensure_caddy.v1", json.RawMessage(`{}`))
	if !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expected privileged capability blocked when allowPriv=false, got %v", err)
	}
	allowPriv = true

	// Gate 1: Disabling provider module returns ErrCapabilityUnavailable + module.ErrModuleDisabled.
	enabled["notes"] = false
	_, err = b.Call(context.Background(), builtinCaller("rss"), "notes.append.v1", json.RawMessage(`{}`))
	if !errors.Is(err, ErrCapabilityUnavailable) || !errors.Is(err, module.ErrModuleDisabled) {
		t.Fatalf("expected ErrCapabilityUnavailable + ErrModuleDisabled when notes disabled, got %v", err)
	}
	enabled["notes"] = true

	// Cycle detection: A -> B -> A must return ErrCapabilityCycle.
	_ = b.Provide("rss", module.CapabilitySpec{ID: "rss.ping.v1", Title: "Ping"}, func(ctx context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return b.Call(ctx, builtinCaller("rss"), "notes.pong.v1", json.RawMessage(`{}`))
	})
	_ = b.Provide("notes", module.CapabilitySpec{ID: "notes.pong.v1", Title: "Pong"}, func(ctx context.Context, _ Caller, _ json.RawMessage) (any, error) {
		return b.Call(ctx, builtinCaller("notes"), "rss.ping.v1", json.RawMessage(`{}`))
	})
	_, err = b.Call(context.Background(), builtinCaller("rss"), "rss.ping.v1", json.RawMessage(`{}`))
	if !errors.Is(err, ErrCapabilityCycle) {
		t.Fatalf("expected ErrCapabilityCycle on A->B->A loop, got %v", err)
	}
}
