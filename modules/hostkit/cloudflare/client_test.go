package cloudflare_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cloudflare"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestHelpers(t *testing.T) {
	if got := cloudflare.CleanDomain("https://Coin.Tping.Life:8443/login"); got != "coin.tping.life" {
		t.Fatalf("CleanDomain got %q", got)
	}
	if got := cloudflare.DetectRecordType("119.28.159.107"); got != "A" {
		t.Fatalf("DetectRecordType IPv4 got %q", got)
	}
	if got := cloudflare.DetectRecordType("2001:db8::1"); got != "AAAA" {
		t.Fatalf("DetectRecordType IPv6 got %q", got)
	}
	if got := cloudflare.DetectRecordType("target.example.com"); got != "CNAME" {
		t.Fatalf("DetectRecordType hostname got %q", got)
	}

	zones := []cloudflare.Zone{
		{ID: "z1", Name: "tping.life"},
		{ID: "z2", Name: "sub.tping.life"},
	}
	if z := cloudflare.MatchZoneForDomain(zones, "coin.tping.life"); z.ID != "z1" {
		t.Fatalf("expected z1, got %+v", z)
	}
	if z := cloudflare.MatchZoneForDomain(zones, "a.sub.tping.life"); z.ID != "z2" {
		t.Fatalf("expected longest match z2, got %+v", z)
	}
}

func TestUpsertDNSRecordCreateAndUpdate(t *testing.T) {
	var records []cloudflare.DNSRecord

	client := cloudflare.NewClient("test-token-123")
	client.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer test-token-123" {
				t.Fatalf("missing bearer token header")
			}
			switch {
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/client/v4/zones") && !strings.Contains(r.URL.Path, "dns_records"):
				return jsonResp(200, map[string]any{
					"success": true,
					"result":  []cloudflare.Zone{{ID: "zone-1", Name: "tping.life", Status: "active"}},
				}), nil

			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/dns_records"):
				return jsonResp(200, map[string]any{
					"success": true,
					"result":  records,
				}), nil

			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dns_records"):
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				rec := cloudflare.DNSRecord{
					ID:        "rec-1",
					ZoneID:    "zone-1",
					ZoneName:  "tping.life",
					Name:      body["name"].(string),
					Type:      body["type"].(string),
					Content:   body["content"].(string),
					Proxied:   body["proxied"].(bool),
					Proxiable: true,
					TTL:       1,
				}
				records = append(records, rec)
				return jsonResp(200, map[string]any{"success": true, "result": rec}), nil

			case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/dns_records/rec-1"):
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				records[0].Content = body["content"].(string)
				records[0].Proxied = body["proxied"].(bool)
				return jsonResp(200, map[string]any{"success": true, "result": records[0]}), nil
			}
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}

	// 1. Create new record (auto zone match + auto A type)
	res1, err := client.UpsertDNSRecord(context.Background(), cloudflare.UpsertRecordRequest{
		Domain:  "https://coin.tping.life:443",
		Content: "119.28.159.107",
		Proxied: true,
	})
	if err != nil {
		t.Fatalf("create upsert failed: %v", err)
	}
	if res1.Action != "created" || res1.Record.Type != "A" || res1.Record.Name != "coin.tping.life" || !res1.Record.Proxied {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// 2. Update existing record
	res2, err := client.UpsertDNSRecord(context.Background(), cloudflare.UpsertRecordRequest{
		Domain:  "coin.tping.life",
		Content: "119.28.159.200",
		Proxied: false,
	})
	if err != nil {
		t.Fatalf("update upsert failed: %v", err)
	}
	if res2.Action != "updated" || res2.Record.Content != "119.28.159.200" || res2.Record.Proxied {
		t.Fatalf("unexpected res2: %+v", res2)
	}
}
