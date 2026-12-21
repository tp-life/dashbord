package headscale

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

type fakeExec struct {
	fn func(args []string) ([]byte, error)
}

func (f fakeExec) Where() string { return "fake" }
func (f fakeExec) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	return f.fn(c.Args)
}

func TestControlClientRESTChannel(t *testing.T) {
	var gotAuth string
	var approved []string
	var savedPolicy string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/node":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nodes": []map[string]any{
					{
						"id":              "1",
						"name":            "macbook",
						"givenName":       "macbook",
						"ipAddresses":     []string{"100.64.0.1"},
						"online":          true,
						"availableRoutes": []string{"192.168.1.0/24", "0.0.0.0/0"},
						"approvedRoutes":  []string{"192.168.1.0/24"},
						"user":            map[string]any{"id": "1", "name": "alice"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/routes":
			// Simulate Headscale 0.26+ where /api/v1/routes is removed -> fallback to node routes!
			http.Error(w, "not found", http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/node/1/approve_routes":
			var body struct {
				Routes []string `json:"routes"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			approved = body.Routes
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/policy":
			var body struct {
				Policy string `json:"policy"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			savedPolicy = body.Policy
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cc := &ControlClient{ServerURL: srv.URL, APIKey: "hs-key-123", HTTP: srv.Client()}
	if cc.Channel() != ChannelREST {
		t.Fatalf("expected ChannelREST, got %s", cc.Channel())
	}

	ctx := context.Background()
	routes, err := cc.ListRoutes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer hs-key-123" {
		t.Fatalf("unexpected auth header: %q", gotAuth)
	}
	if len(routes) != 2 {
		t.Fatalf("expected 2 routes extracted from node, got %+v", routes)
	}
	if err := cc.SetRouteEnabled(ctx, "1|0.0.0.0/0", "1", "0.0.0.0/0", true); err != nil {
		t.Fatal(err)
	}
	if len(approved) != 2 {
		t.Fatalf("expected both routes approved, got %v", approved)
	}
	if err := cc.SetPolicy(ctx, `{"acls":[]}`); err != nil {
		t.Fatal(err)
	}
	if savedPolicy != `{"acls":[]}` {
		t.Fatalf("unexpected policy saved: %q", savedPolicy)
	}
}

func TestControlClientCLIFallbackAndMintKey(t *testing.T) {
	cc := &ControlClient{
		Exec: fakeExec{fn: func(args []string) ([]byte, error) {
			cmd := strings.Join(args, " ")
			switch {
			case strings.HasPrefix(cmd, "apikeys create"):
				return []byte("Warning: keep this secret\nhs-minted-key-999\n"), nil
			case strings.HasPrefix(cmd, "users list"):
				return []byte(`[{"id":1,"name":"alice"}]`), nil
			default:
				return []byte(`[]`), nil
			}
		}},
	}
	if cc.Channel() != ChannelCLI {
		t.Fatalf("expected ChannelCLI, got %s", cc.Channel())
	}
	ctx := context.Background()
	key, err := cc.MintAPIKey(ctx, "365d")
	if err != nil {
		t.Fatal(err)
	}
	if key != "hs-minted-key-999" {
		t.Fatalf("unexpected minted key: %q", key)
	}
	users, err := cc.ListUsers(ctx)
	if err != nil || len(users) != 1 || users[0].Name != "alice" {
		t.Fatalf("unexpected CLI users: %+v err=%v", users, err)
	}
}
