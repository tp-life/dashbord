package headscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

// Channel describes which transport a ControlClient is using.
type Channel string

const (
	ChannelREST Channel = "rest"
	ChannelCLI  Channel = "cli"
)

// Executor runs a command on the Headscale host (this machine or a managed host over SSH).
// The flagship's connector.Executor satisfies it.
type Executor interface {
	Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error)
	// Where describes the target for logs and error messages.
	Where() string
}

// ControlClient manages a Headscale control plane via hybrid channels:
// 1. REST API (/api/v1/* with Bearer APIKey) when ServerURL + APIKey are present (fast, works for external servers).
// 2. SSH / local CLI (`headscale ... -o json`) automatic fallback when Exec is available.
type ControlClient struct {
	ServerURL string
	APIKey    string
	Exec      Executor
	HTTP      *http.Client
}

// Channel returns the active transport channel.
func (c *ControlClient) Channel() Channel {
	if strings.TrimSpace(c.ServerURL) != "" && strings.TrimSpace(c.APIKey) != "" {
		return ChannelREST
	}
	return ChannelCLI
}

func (c *ControlClient) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 12 * time.Second}
}

func (c *ControlClient) baseURL() string {
	return strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
}

// ---------- domain models ----------

type Node struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	GivenName       string   `json:"given_name"`
	User            string   `json:"user"`
	UserID          string   `json:"user_id,omitempty"`
	IPAddresses     []string `json:"ip_addresses"`
	Online          bool     `json:"online"`
	LastSeen        string   `json:"last_seen,omitempty"`
	Expiry          string   `json:"expiry,omitempty"`
	ForcedTags      []string `json:"forced_tags,omitempty"`
	ValidTags       []string `json:"valid_tags,omitempty"`
	AvailableRoutes []string `json:"available_routes,omitempty"`
	ApprovedRoutes  []string `json:"approved_routes,omitempty"`
	SubnetRoutes    []string `json:"subnet_routes,omitempty"`
}

type Route struct {
	ID         string `json:"id"`
	NodeID     string `json:"node_id"`
	NodeName   string `json:"node_name"`
	Prefix     string `json:"prefix"`
	Advertised bool   `json:"advertised"`
	Enabled    bool   `json:"enabled"`
	IsPrimary  bool   `json:"is_primary"`
}

type User struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at,omitempty"`
}

type PreAuthKey struct {
	ID         string   `json:"id"`
	Key        string   `json:"key,omitempty"`
	User       string   `json:"user"`
	Reusable   bool     `json:"reusable"`
	Ephemeral  bool     `json:"ephemeral"`
	Used       bool     `json:"used"`
	Expiration string   `json:"expiration,omitempty"`
	CreatedAt  string   `json:"created_at,omitempty"`
	ACLTags    []string `json:"acl_tags,omitempty"`
}

type CreatePreAuthKeyInput struct {
	User       string   `json:"user"`
	UserID     string   `json:"user_id,omitempty"`
	Reusable   bool     `json:"reusable"`
	Ephemeral  bool     `json:"ephemeral"`
	Expiration string   `json:"expiration"` // e.g. "24h", "168h", "720h"
	ACLTags    []string `json:"acl_tags,omitempty"`
}

// ---------- REST helpers ----------

func (c *ControlClient) restReq(ctx context.Context, method, apiPath string, body any, out any) error {
	if c.baseURL() == "" || strings.TrimSpace(c.APIKey) == "" {
		return errors.New("未配置 Headscale 地址或 API Key")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+apiPath, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("Headscale API 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		var errBody struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil {
			if errBody.Message != "" {
				msg = errBody.Message
			} else if errBody.Error != "" {
				msg = errBody.Error
			}
		}
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		return fmt.Errorf("Headscale API (%d): %s", resp.StatusCode, msg)
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析 Headscale API 响应失败: %w", err)
		}
	}
	return nil
}

func (c *ControlClient) cliRun(ctx context.Context, args ...string) ([]byte, error) {
	if c.Exec == nil {
		return nil, errors.New("未配置 Headscale API Key，也未关联可执行的 Headscale 主机")
	}
	return c.Exec.Run(ctx, cmdkit.Cmd{Name: "headscale", Args: args, Sudo: true})
}

func extractJSON(b []byte) []byte {
	s := string(b)
	for i := 0; i < len(s); i++ {
		if s[i] == '{' || s[i] == '[' {
			cand := strings.TrimSpace(s[i:])
			if json.Valid([]byte(cand)) {
				return []byte(cand)
			}
		}
	}
	return bytes.TrimSpace(b)
}

// ---------- Mint API Key via SSH / local CLI ----------

// MintAPIKey generates a new Headscale API key on the managed host using `headscale apikeys create`.
func (c *ControlClient) MintAPIKey(ctx context.Context, expiration string) (string, error) {
	if expiration == "" {
		expiration = "365d"
	}
	out, err := c.cliRun(ctx, "apikeys", "create", "-e", expiration)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.Contains(line, " ") {
			return line, nil
		}
	}
	return "", errors.New("未能从 headscale apikeys create 输出中解析密钥")
}

// ---------- Nodes ----------

type rawHSNode struct {
	ID              any      `json:"id"`
	Name            string   `json:"name"`
	GivenName       string   `json:"givenName"`
	GivenNameSnake  string   `json:"given_name"`
	IPAddresses     []string `json:"ipAddresses"`
	IPAddressesSnk  []string `json:"ip_addresses"`
	Online          bool     `json:"online"`
	LastSeen        any      `json:"lastSeen"`
	LastSeenSnk     any      `json:"last_seen"`
	Expiry          any      `json:"expiry"`
	ForcedTags      []string `json:"forcedTags"`
	ForcedTagsSnk   []string `json:"forced_tags"`
	ValidTags       []string `json:"validTags"`
	ValidTagsSnk    []string `json:"valid_tags"`
	AvailableRoutes []string `json:"availableRoutes"`
	AvailableSnk    []string `json:"available_routes"`
	ApprovedRoutes  []string `json:"approvedRoutes"`
	ApprovedSnk     []string `json:"approved_routes"`
	SubnetRoutes    []string `json:"subnetRoutes"`
	SubnetSnk       []string `json:"subnet_routes"`
	User            *struct {
		ID   any    `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
}

func anyStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case json.Number:
		return x.String()
	case map[string]any:
		// Headscale protobuf JSON timestamps can be {"seconds": 1234567890}.
		if sec, ok := x["seconds"]; ok {
			if n, err := strconv.ParseInt(anyStr(sec), 10, 64); err == nil && n > 0 {
				return time.Unix(n, 0).UTC().Format(time.RFC3339)
			}
		}
	}
	return ""
}

func firstSlice(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	if len(b) > 0 {
		return b
	}
	return []string{}
}

func firstStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func normalizeNode(r rawHSNode) Node {
	n := Node{
		ID:              anyStr(r.ID),
		Name:            r.Name,
		GivenName:       firstStr(r.GivenName, r.GivenNameSnake),
		IPAddresses:     firstSlice(r.IPAddresses, r.IPAddressesSnk),
		Online:          r.Online,
		LastSeen:        firstStr(anyStr(r.LastSeen), anyStr(r.LastSeenSnk)),
		Expiry:          anyStr(r.Expiry),
		ForcedTags:      firstSlice(r.ForcedTags, r.ForcedTagsSnk),
		ValidTags:       firstSlice(r.ValidTags, r.ValidTagsSnk),
		AvailableRoutes: firstSlice(r.AvailableRoutes, r.AvailableSnk),
		ApprovedRoutes:  firstSlice(r.ApprovedRoutes, r.ApprovedSnk),
		SubnetRoutes:    firstSlice(r.SubnetRoutes, r.SubnetSnk),
	}
	if n.GivenName == "" {
		n.GivenName = n.Name
	}
	if r.User != nil {
		n.User = r.User.Name
		n.UserID = anyStr(r.User.ID)
	}
	return n
}

func (c *ControlClient) ListNodes(ctx context.Context) ([]Node, error) {
	var raw []rawHSNode
	if c.Channel() == ChannelREST {
		var resp struct {
			Nodes []rawHSNode `json:"nodes"`
		}
		if err := c.restReq(ctx, http.MethodGet, "/api/v1/node", nil, &resp); err != nil {
			return nil, err
		}
		raw = resp.Nodes
	} else {
		out, err := c.cliRun(ctx, "nodes", "list", "-o", "json")
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(extractJSON(out), &raw); err != nil {
			return nil, fmt.Errorf("解析节点列表失败: %w", err)
		}
	}
	nodes := make([]Node, 0, len(raw))
	for _, r := range raw {
		nodes = append(nodes, normalizeNode(r))
	}
	return nodes, nil
}

func (c *ControlClient) RenameNode(ctx context.Context, nodeID, newName string) error {
	nodeID, newName = strings.TrimSpace(nodeID), strings.TrimSpace(newName)
	if nodeID == "" || newName == "" {
		return errors.New("节点 ID 和新名称不能为空")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/node/"+url.PathEscape(nodeID)+"/rename/"+url.PathEscape(newName), nil, nil)
	}
	_, err := c.cliRun(ctx, "nodes", "rename", "-i", nodeID, newName)
	return err
}

func (c *ControlClient) DeleteNode(ctx context.Context, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("节点 ID 不能为空")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodDelete, "/api/v1/node/"+url.PathEscape(nodeID), nil, nil)
	}
	_, err := c.cliRun(ctx, "nodes", "delete", "-i", nodeID, "--force")
	return err
}

func (c *ControlClient) ExpireNode(ctx context.Context, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("节点 ID 不能为空")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/node/"+url.PathEscape(nodeID)+"/expire", nil, nil)
	}
	_, err := c.cliRun(ctx, "nodes", "expire", "-i", nodeID)
	return err
}

func (c *ControlClient) SetNodeTags(ctx context.Context, nodeID string, tags []string) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("节点 ID 不能为空")
	}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "tag:") {
			t = "tag:" + t
		}
		clean = append(clean, t)
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/node/"+url.PathEscape(nodeID)+"/tags", map[string]any{"tags": clean}, nil)
	}
	args := []string{"nodes", "tag", "-i", nodeID}
	for _, t := range clean {
		args = append(args, "-t", t)
	}
	_, err := c.cliRun(ctx, args...)
	return err
}

func (c *ControlClient) MoveNode(ctx context.Context, nodeID, user string) error {
	nodeID, user = strings.TrimSpace(nodeID), strings.TrimSpace(user)
	if nodeID == "" || user == "" {
		return errors.New("节点 ID 和目标用户不能为空")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/node/"+url.PathEscape(nodeID)+"/user", map[string]any{"user": user}, nil)
	}
	_, err := c.cliRun(ctx, "nodes", "move", "-i", nodeID, "-u", user)
	return err
}

// ---------- Routes (compatible with both Headscale <=0.25 /api/v1/routes and >=0.26 node approve_routes) ----------

type rawHSRoute struct {
	ID         any    `json:"id"`
	Prefix     string `json:"prefix"`
	Advertised bool   `json:"advertised"`
	Enabled    bool   `json:"enabled"`
	IsPrimary  bool   `json:"isPrimary"`
	IsPrimSnk  bool   `json:"is_primary"`
	Node       *struct {
		ID        any    `json:"id"`
		Name      string `json:"name"`
		GivenName string `json:"givenName"`
	} `json:"node"`
}

func (c *ControlClient) ListRoutes(ctx context.Context) ([]Route, error) {
	if c.Channel() == ChannelREST {
		var resp struct {
			Routes []rawHSRoute `json:"routes"`
		}
		if err := c.restReq(ctx, http.MethodGet, "/api/v1/routes", nil, &resp); err == nil {
			return normalizeRoutes(resp.Routes), nil
		}
		// Headscale 0.26+ removed /api/v1/routes and moved routes onto Node objects.
		nodes, err := c.ListNodes(ctx)
		if err != nil {
			return nil, err
		}
		return routesFromNodes(nodes), nil
	}
	out, err := c.cliRun(ctx, "routes", "list", "-o", "json")
	if err == nil {
		var raw []rawHSRoute
		if json.Unmarshal(extractJSON(out), &raw) == nil {
			return normalizeRoutes(raw), nil
		}
	}
	nodes, err := c.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	return routesFromNodes(nodes), nil
}

func normalizeRoutes(raw []rawHSRoute) []Route {
	out := make([]Route, 0, len(raw))
	for _, r := range raw {
		rt := Route{
			ID:         anyStr(r.ID),
			Prefix:     r.Prefix,
			Advertised: r.Advertised,
			Enabled:    r.Enabled,
			IsPrimary:  r.IsPrimary || r.IsPrimSnk,
		}
		if r.Node != nil {
			rt.NodeID = anyStr(r.Node.ID)
			rt.NodeName = firstStr(r.Node.GivenName, r.Node.Name)
		}
		out = append(out, rt)
	}
	return out
}

func routesFromNodes(nodes []Node) []Route {
	var out []Route
	for _, n := range nodes {
		approved := map[string]bool{}
		for _, r := range n.ApprovedRoutes {
			approved[r] = true
		}
		subnet := map[string]bool{}
		for _, r := range n.SubnetRoutes {
			subnet[r] = true
		}
		seen := map[string]bool{}
		for _, prefix := range append(append([]string{}, n.AvailableRoutes...), n.ApprovedRoutes...) {
			if prefix == "" || seen[prefix] {
				continue
			}
			seen[prefix] = true
			out = append(out, Route{
				ID:         n.ID + "|" + prefix,
				NodeID:     n.ID,
				NodeName:   firstStr(n.GivenName, n.Name),
				Prefix:     prefix,
				Advertised: true,
				Enabled:    approved[prefix],
				IsPrimary:  subnet[prefix],
			})
		}
	}
	return out
}

// SetRouteEnabled approves or disables a subnet/exit route across both legacy route-ID APIs and
// Headscale 0.26+ node approve_routes APIs.
func (c *ControlClient) SetRouteEnabled(ctx context.Context, routeID, nodeID, prefix string, enable bool) error {
	routeID = strings.TrimSpace(routeID)
	nodeID = strings.TrimSpace(nodeID)
	prefix = strings.TrimSpace(prefix)

	// New Headscale 0.26+ style route IDs synthesized from nodeID|prefix.
	if strings.Contains(routeID, "|") {
		parts := strings.SplitN(routeID, "|", 2)
		if nodeID == "" {
			nodeID = parts[0]
		}
		if prefix == "" {
			prefix = parts[1]
		}
		return c.updateNodeApprovedRoutes(ctx, nodeID, prefix, enable)
	}

	if c.Channel() == ChannelREST {
		action := "disable"
		if enable {
			action = "enable"
		}
		err := c.restReq(ctx, http.MethodPost, "/api/v1/routes/"+url.PathEscape(routeID)+"/"+action, nil, nil)
		if err == nil {
			return nil
		}
		if nodeID != "" && prefix != "" {
			return c.updateNodeApprovedRoutes(ctx, nodeID, prefix, enable)
		}
		return err
	}

	action := "disable"
	if enable {
		action = "enable"
	}
	if _, err := c.cliRun(ctx, "routes", action, "-r", routeID); err == nil {
		return nil
	} else if nodeID != "" && prefix != "" {
		return c.updateNodeApprovedRoutes(ctx, nodeID, prefix, enable)
	} else {
		return err
	}
}

func (c *ControlClient) updateNodeApprovedRoutes(ctx context.Context, nodeID, prefix string, enable bool) error {
	nodes, err := c.ListNodes(ctx)
	if err != nil {
		return err
	}
	var current []string
	found := false
	for _, n := range nodes {
		if n.ID == nodeID {
			current = append(current, n.ApprovedRoutes...)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("未找到节点 %s", nodeID)
	}
	next := make([]string, 0, len(current)+1)
	seen := map[string]bool{}
	for _, r := range current {
		if !enable && r == prefix {
			continue
		}
		if !seen[r] {
			seen[r] = true
			next = append(next, r)
		}
	}
	if enable && !seen[prefix] {
		next = append(next, prefix)
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/node/"+url.PathEscape(nodeID)+"/approve_routes", map[string]any{"routes": next}, nil)
	}
	_, err = c.cliRun(ctx, "nodes", "approve-routes", "-i", nodeID, "-r", strings.Join(next, ","))
	return err
}

// ---------- Users ----------

type rawHSUser struct {
	ID           any    `json:"id"`
	Name         string `json:"name"`
	CreatedAt    any    `json:"createdAt"`
	CreatedAtSnk any    `json:"created_at"`
}

func (c *ControlClient) ListUsers(ctx context.Context) ([]User, error) {
	var raw []rawHSUser
	if c.Channel() == ChannelREST {
		var resp struct {
			Users []rawHSUser `json:"users"`
		}
		if err := c.restReq(ctx, http.MethodGet, "/api/v1/user", nil, &resp); err != nil {
			return nil, err
		}
		raw = resp.Users
	} else {
		out, err := c.cliRun(ctx, "users", "list", "-o", "json")
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(extractJSON(out), &raw); err != nil {
			return nil, fmt.Errorf("解析用户列表失败: %w", err)
		}
	}
	users := make([]User, 0, len(raw))
	for _, r := range raw {
		users = append(users, User{
			ID:        anyStr(r.ID),
			Name:      r.Name,
			CreatedAt: firstStr(anyStr(r.CreatedAt), anyStr(r.CreatedAtSnk)),
		})
	}
	return users, nil
}

func (c *ControlClient) CreateUser(ctx context.Context, name string) (*User, error) {
	name = strings.TrimSpace(name)
	if !userRe.MatchString(name) {
		return nil, errors.New("用户名只能包含小写字母、数字、点、下划线和连字符，且以小写字母开头")
	}
	if c.Channel() == ChannelREST {
		var resp struct {
			User rawHSUser `json:"user"`
		}
		if err := c.restReq(ctx, http.MethodPost, "/api/v1/user", map[string]string{"name": name}, &resp); err != nil {
			return nil, err
		}
		return &User{ID: anyStr(resp.User.ID), Name: firstStr(resp.User.Name, name), CreatedAt: anyStr(resp.User.CreatedAt)}, nil
	}
	if _, err := c.cliRun(ctx, "users", "create", name); err != nil {
		return nil, err
	}
	return &User{Name: name}, nil
}

func (c *ControlClient) DeleteUser(ctx context.Context, userID, name string) error {
	target := firstStr(userID, name)
	if target == "" {
		return errors.New("缺少用户标识")
	}
	if c.Channel() == ChannelREST {
		if userID != "" {
			if err := c.restReq(ctx, http.MethodDelete, "/api/v1/user/"+url.PathEscape(userID), nil, nil); err == nil {
				return nil
			}
		}
		return c.restReq(ctx, http.MethodDelete, "/api/v1/user/"+url.PathEscape(firstStr(name, userID)), nil, nil)
	}
	if userID != "" {
		if _, err := c.cliRun(ctx, "users", "destroy", "-i", userID, "--force"); err == nil {
			return nil
		}
	}
	_, err := c.cliRun(ctx, "users", "destroy", "-n", firstStr(name, userID), "--force")
	return err
}

// ---------- PreAuthKeys ----------

type rawHSPAK struct {
	ID         any      `json:"id"`
	Key        string   `json:"key"`
	User       any      `json:"user"`
	Reusable   bool     `json:"reusable"`
	Ephemeral  bool     `json:"ephemeral"`
	Used       bool     `json:"used"`
	Expiration any      `json:"expiration"`
	CreatedAt  any      `json:"createdAt"`
	CreatedSnk any      `json:"created_at"`
	ACLTags    []string `json:"aclTags"`
	ACLTagsSnk []string `json:"acl_tags"`
}

func normalizePAK(r rawHSPAK, fallbackUser string) PreAuthKey {
	u := fallbackUser
	switch x := r.User.(type) {
	case string:
		if x != "" {
			u = x
		}
	case map[string]any:
		if nm, ok := x["name"].(string); ok && nm != "" {
			u = nm
		}
	}
	return PreAuthKey{
		ID:         anyStr(r.ID),
		Key:        r.Key,
		User:       u,
		Reusable:   r.Reusable,
		Ephemeral:  r.Ephemeral,
		Used:       r.Used,
		Expiration: anyStr(r.Expiration),
		CreatedAt:  firstStr(anyStr(r.CreatedAt), anyStr(r.CreatedSnk)),
		ACLTags:    firstSlice(r.ACLTags, r.ACLTagsSnk),
	}
}

func (c *ControlClient) ListPreAuthKeys(ctx context.Context, user, userID string) ([]PreAuthKey, error) {
	u := firstStr(userID, user)
	if u == "" {
		return []PreAuthKey{}, nil
	}
	var raw []rawHSPAK
	if c.Channel() == ChannelREST {
		var resp struct {
			Keys []rawHSPAK `json:"preAuthKeys"`
		}
		err := c.restReq(ctx, http.MethodGet, "/api/v1/preauthkey?user="+url.QueryEscape(u), nil, &resp)
		if err != nil && user != "" && user != u {
			err = c.restReq(ctx, http.MethodGet, "/api/v1/preauthkey?user="+url.QueryEscape(user), nil, &resp)
		}
		if err != nil {
			return nil, err
		}
		raw = resp.Keys
	} else {
		out, err := c.cliRun(ctx, "preauthkeys", "list", "--user", u, "-o", "json")
		if err != nil && user != "" && user != u {
			out, err = c.cliRun(ctx, "preauthkeys", "list", "--user", user, "-o", "json")
		}
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(out)) > 0 {
			if err := json.Unmarshal(extractJSON(out), &raw); err != nil {
				return nil, fmt.Errorf("解析预授权密钥列表失败: %w", err)
			}
		}
	}
	out := make([]PreAuthKey, 0, len(raw))
	for _, r := range raw {
		out = append(out, normalizePAK(r, firstStr(user, userID)))
	}
	return out, nil
}

func (c *ControlClient) CreatePreAuthKey(ctx context.Context, in CreatePreAuthKeyInput) (*PreAuthKey, error) {
	u := firstStr(in.UserID, in.User)
	if u == "" {
		return nil, errors.New("请选择用户")
	}
	expStr := strings.TrimSpace(in.Expiration)
	if expStr == "" {
		expStr = "24h"
	}
	dur, err := time.ParseDuration(expStr)
	if err != nil || dur <= 0 {
		return nil, fmt.Errorf("有效期格式不正确（如 24h、168h）: %s", expStr)
	}
	tags := make([]string, 0, len(in.ACLTags))
	for _, t := range in.ACLTags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "tag:") {
			t = "tag:" + t
		}
		tags = append(tags, t)
	}

	if c.Channel() == ChannelREST {
		expTime := time.Now().UTC().Add(dur).Format(time.RFC3339)
		payload := map[string]any{
			"user":       u,
			"reusable":   in.Reusable,
			"ephemeral":  in.Ephemeral,
			"expiration": expTime,
			"aclTags":    tags,
		}
		var resp struct {
			Key rawHSPAK `json:"preAuthKey"`
		}
		err := c.restReq(ctx, http.MethodPost, "/api/v1/preauthkey", payload, &resp)
		if err != nil && in.User != "" && in.User != u {
			payload["user"] = in.User
			err = c.restReq(ctx, http.MethodPost, "/api/v1/preauthkey", payload, &resp)
		}
		if err != nil {
			return nil, err
		}
		pk := normalizePAK(resp.Key, firstStr(in.User, in.UserID))
		return &pk, nil
	}

	args := []string{"preauthkeys", "create", "--user", u, "--expiration", expStr, "-o", "json"}
	if in.Reusable {
		args = append(args, "--reusable")
	}
	if in.Ephemeral {
		args = append(args, "--ephemeral")
	}
	if len(tags) > 0 {
		args = append(args, "--tags", strings.Join(tags, ","))
	}
	out, err := c.cliRun(ctx, args...)
	if err != nil {
		return nil, err
	}
	var raw rawHSPAK
	if json.Unmarshal(extractJSON(out), &raw) == nil && raw.Key != "" {
		pk := normalizePAK(raw, firstStr(in.User, in.UserID))
		return &pk, nil
	}
	return nil, errors.New("生成预授权密钥失败：输出格式异常")
}

func (c *ControlClient) ExpirePreAuthKey(ctx context.Context, user, key string) error {
	user, key = strings.TrimSpace(user), strings.TrimSpace(key)
	if key == "" {
		return errors.New("缺少密钥")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPost, "/api/v1/preauthkey/expire", map[string]string{"user": user, "key": key}, nil)
	}
	args := []string{"preauthkeys", "expire", key}
	if user != "" {
		args = append(args, "--user", user)
	}
	_, err := c.cliRun(ctx, args...)
	return err
}

// ---------- ACL Policy ----------

func (c *ControlClient) GetPolicy(ctx context.Context) (string, error) {
	if c.Channel() == ChannelREST {
		var resp struct {
			Policy string `json:"policy"`
		}
		if err := c.restReq(ctx, http.MethodGet, "/api/v1/policy", nil, &resp); err != nil {
			return "", err
		}
		return resp.Policy, nil
	}
	out, err := c.cliRun(ctx, "policy", "get")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (c *ControlClient) SetPolicy(ctx context.Context, policy string) error {
	if strings.TrimSpace(policy) == "" {
		return errors.New("ACL 策略内容不能为空")
	}
	if c.Channel() == ChannelREST {
		return c.restReq(ctx, http.MethodPut, "/api/v1/policy", map[string]string{"policy": policy}, nil)
	}
	return errors.New("CLI 模式暂不支持直接写入 ACL 策略，请先一键签发 API Key 开启 REST 通道（并确保 headscale 配置 policy.mode 为 database）")
}
