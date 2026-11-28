package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultBaseURL = "https://api.cloudflare.com/client/v4"

type Client struct {
	Token      string
	BaseURL    string
	HTTPClient *http.Client
}

func NewClient(token string) *Client {
	return &Client{
		Token:   strings.TrimSpace(token),
		BaseURL: DefaultBaseURL,
		HTTPClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

type Zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type DNSRecord struct {
	ID         string `json:"id"`
	ZoneID     string `json:"zone_id"`
	ZoneName   string `json:"zone_name"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Content    string `json:"content"`
	Proxied    bool   `json:"proxied"`
	Proxiable  bool   `json:"proxiable"`
	TTL        int    `json:"ttl"`
	Comment    string `json:"comment,omitempty"`
	ModifiedOn string `json:"modified_on,omitempty"`
}

type UpsertRecordRequest struct {
	ZoneID  string `json:"zone_id"`
	Domain  string `json:"domain"`
	Type    string `json:"type"` // A | AAAA | CNAME | TXT (auto-detected if empty)
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	TTL     int    `json:"ttl"` // 1 = Auto
	Comment string `json:"comment"`
}

type UpsertRecordResult struct {
	Action string    `json:"action"` // created | updated
	Zone   Zone      `json:"zone"`
	Record DNSRecord `json:"record"`
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cfResponse[T any] struct {
	Success bool      `json:"success"`
	Errors  []cfError `json:"errors"`
	Result  T         `json:"result"`
}

func (c *Client) baseURL() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	if strings.TrimSpace(c.Token) == "" {
		return errors.New("未配置 Cloudflare API Token")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("请求 Cloudflare API 失败: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("读取 Cloudflare 响应失败: %w", err)
	}

	var envelope struct {
		Success bool            `json:"success"`
		Errors  []cfError       `json:"errors"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("Cloudflare API 返回异常 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if !envelope.Success || resp.StatusCode >= 400 {
		var msgs []string
		for _, e := range envelope.Errors {
			msgs = append(msgs, fmt.Sprintf("[%d] %s", e.Code, e.Message))
		}
		if len(msgs) == 0 {
			return fmt.Errorf("Cloudflare API 请求失败 (HTTP %d)", resp.StatusCode)
		}
		return errors.New("Cloudflare API 错误: " + strings.Join(msgs, "; "))
	}
	if out != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("解析 Cloudflare 响应失败: %w", err)
		}
	}
	return nil
}

// VerifyToken checks whether the API Token is valid and returns available zones.
func (c *Client) VerifyToken(ctx context.Context) ([]Zone, error) {
	var verify struct {
		Status string `json:"status"`
	}
	// Verify endpoint may fail on some scoped account tokens, so we check zones as definitive proof.
	_ = c.do(ctx, http.MethodGet, "/user/tokens/verify", nil, &verify)
	zones, err := c.ListZones(ctx)
	if err != nil {
		return nil, err
	}
	return zones, nil
}

// ListZones returns all active/pending zones accessible by the API Token.
func (c *Client) ListZones(ctx context.Context) ([]Zone, error) {
	var zones []Zone
	if err := c.do(ctx, http.MethodGet, "/zones?per_page=50&order=name&direction=asc", nil, &zones); err != nil {
		return nil, err
	}
	if zones == nil {
		zones = []Zone{}
	}
	return zones, nil
}

// ListDNSRecords returns DNS records in a given zone.
func (c *Client) ListDNSRecords(ctx context.Context, zoneID, nameFilter string) ([]DNSRecord, error) {
	if strings.TrimSpace(zoneID) == "" {
		return nil, errors.New("zone_id 不能为空")
	}
	q := url.Values{}
	q.Set("per_page", "200")
	if strings.TrimSpace(nameFilter) != "" {
		q.Set("name", CleanDomain(nameFilter))
	}
	var records []DNSRecord
	path := fmt.Sprintf("/zones/%s/dns_records?%s", url.PathEscape(zoneID), q.Encode())
	if err := c.do(ctx, http.MethodGet, path, nil, &records); err != nil {
		return nil, err
	}
	if records == nil {
		records = []DNSRecord{}
	}
	return records, nil
}

// DeleteDNSRecord deletes a DNS record by ID.
func (c *Client) DeleteDNSRecord(ctx context.Context, zoneID, recordID string) error {
	if strings.TrimSpace(zoneID) == "" || strings.TrimSpace(recordID) == "" {
		return errors.New("zone_id 和 record_id 不能为空")
	}
	path := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(zoneID), url.PathEscape(recordID))
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// UpsertDNSRecord creates or updates a DNS record for the given domain,
// automatically matching the longest matching Zone when ZoneID is empty.
func (c *Client) UpsertDNSRecord(ctx context.Context, req UpsertRecordRequest) (*UpsertRecordResult, error) {
	domain := CleanDomain(req.Domain)
	if domain == "" {
		return nil, errors.New("域名不能为空")
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return nil, errors.New("解析目标值（IP 或域名）不能为空")
	}

	recType := strings.ToUpper(strings.TrimSpace(req.Type))
	if recType == "" {
		recType = DetectRecordType(content)
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = 1 // Auto
	}
	proxied := req.Proxied
	if recType != "A" && recType != "AAAA" && recType != "CNAME" {
		proxied = false
	}

	zones, err := c.ListZones(ctx)
	if err != nil {
		return nil, err
	}
	var matched Zone
	if strings.TrimSpace(req.ZoneID) != "" {
		for _, z := range zones {
			if z.ID == req.ZoneID {
				matched = z
				break
			}
		}
		if matched.ID == "" {
			matched = Zone{ID: req.ZoneID}
		}
	} else {
		matched = MatchZoneForDomain(zones, domain)
	}
	if matched.ID == "" {
		return nil, fmt.Errorf("未在 Cloudflare 账号中找到与域名 %q 匹配的根域名 Zone", domain)
	}

	// If user typed a short subdomain label (e.g. "coin") with a ZoneID selected, expand to FQDN.
	if matched.Name != "" && !strings.Contains(domain, ".") {
		if domain == "@" {
			domain = matched.Name
		} else {
			domain = domain + "." + matched.Name
		}
	}

	existingList, err := c.ListDNSRecords(ctx, matched.ID, domain)
	if err != nil {
		return nil, err
	}
	var existing *DNSRecord
	for i := range existingList {
		r := existingList[i]
		if strings.EqualFold(r.Name, domain) && strings.EqualFold(r.Type, recType) {
			existing = &r
			break
		}
	}

	payload := map[string]any{
		"type":    recType,
		"name":    domain,
		"content": content,
		"ttl":     ttl,
		"proxied": proxied,
	}
	if strings.TrimSpace(req.Comment) != "" {
		payload["comment"] = strings.TrimSpace(req.Comment)
	}

	var saved DNSRecord
	action := "created"
	if existing != nil {
		action = "updated"
		path := fmt.Sprintf("/zones/%s/dns_records/%s", url.PathEscape(matched.ID), url.PathEscape(existing.ID))
		if err := c.do(ctx, http.MethodPut, path, payload, &saved); err != nil {
			return nil, err
		}
	} else {
		path := fmt.Sprintf("/zones/%s/dns_records", url.PathEscape(matched.ID))
		if err := c.do(ctx, http.MethodPost, path, payload, &saved); err != nil {
			return nil, err
		}
	}
	if saved.ZoneID == "" {
		saved.ZoneID = matched.ID
	}
	if saved.ZoneName == "" {
		saved.ZoneName = matched.Name
	}

	return &UpsertRecordResult{
		Action: action,
		Zone:   matched,
		Record: saved,
	}, nil
}

// CleanDomain strips scheme, path, port, and trailing dot from a domain/listen_addr string.
func CleanDomain(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSuffix(s, ".")
	return strings.ToLower(strings.TrimSpace(s))
}

// DetectRecordType infers A, AAAA, or CNAME from target content.
func DetectRecordType(content string) string {
	ip := net.ParseIP(strings.TrimSpace(content))
	if ip != nil {
		if ip.To4() != nil {
			return "A"
		}
		return "AAAA"
	}
	return "CNAME"
}

// MatchZoneForDomain picks the longest suffix matching zone for the given domain.
func MatchZoneForDomain(zones []Zone, domain string) Zone {
	d := CleanDomain(domain)
	var best Zone
	for _, z := range zones {
		zn := strings.ToLower(strings.TrimSpace(z.Name))
		if zn == "" {
			continue
		}
		if d == zn || strings.HasSuffix(d, "."+zn) {
			if len(zn) > len(best.Name) {
				best = z
			}
		}
	}
	return best
}
