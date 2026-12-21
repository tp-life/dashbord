package tailscale

// One-time pre-auth keys for adding a managed host to the tailnet (deploy · 加入 tailnet): generated
// on the machine that runs Headscale, so joining needs no browser login and no manual approval.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/connector"
)

// JoinInfo is what the deploy module needs to join a host to this tailnet.
type JoinInfo struct {
	LoginServer   string `json:"login_server"`   // this device's control server ("" = Tailscale's own)
	HeadscaleHost string `json:"headscale_host"` // where Headscale runs; "" = keys cannot be generated
	HeadscaleUser string `json:"headscale_user"`
}

// JoinInfo reports the saved Headscale location/user and this device's control server.
func (t *Integration) JoinInfo(ctx context.Context) JoinInfo {
	cfg := t.config()
	info := JoinInfo{
		HeadscaleHost: strings.TrimSpace(cfg.Settings["headscale_host"]),
		HeadscaleUser: strings.TrimSpace(cfg.Get(t.Spec(), "headscale_user")),
	}
	if c, err := t.cliFor(cfg); err == nil {
		if pr, err := c.prefs(ctx); err == nil && !isTailscaleControl(pr.ControlURL) {
			info.LoginServer = strings.TrimRight(pr.ControlURL, "/")
		}
	}
	return info
}

func isTailscaleControl(u string) bool {
	u = strings.ToLower(strings.TrimSpace(u))
	return u == "" || strings.Contains(u, "tailscale.com")
}

// CreatePreauthKey creates a single-use pre-auth key (valid 30 minutes) for user on the saved
// Headscale machine. An empty user falls back to the saved Headscale user.
func (t *Integration) CreatePreauthKey(ctx context.Context, user string) (string, error) {
	info := t.JoinInfo(ctx)
	if info.HeadscaleHost == "" {
		return "", errors.New("尚未记录 Headscale 所在的机器：请先在 Tailscale · 批准设备中选择一次，或手动填写预授权密钥")
	}
	user = strings.TrimSpace(user)
	if user == "" {
		user = info.HeadscaleUser
	}
	if !headscaleUserRe.MatchString(user) {
		return "", errors.New("请填写 Headscale 用户名（字母、数字以及 . _ @ + -）")
	}
	ex, err := connector.ResolveExecutor(info.HeadscaleHost, t.st, t.local)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	hs := hsRunner(func(args ...string) ([]byte, error) {
		return ex.Run(ctx, cmdkit.Cmd{Name: "headscale", Args: args, Sudo: true})
	})
	id, found, err := findHeadscaleUser(hs, user)
	if err != nil {
		return "", fmt.Errorf("无法在 %s 上执行 headscale：%w", ex.Where(), err)
	}
	if !found {
		return "", fmt.Errorf("Headscale 上不存在用户 %s", user)
	}
	create := func(u string) ([]byte, error) {
		return hs("preauthkeys", "create", "--user", u, "--expiration", "30m", "-o", "json")
	}
	// Headscale versions differ on whether --user takes the name or the numeric ID.
	out, err := create(user)
	if err != nil && id != "" && id != user {
		out, err = create(id)
	}
	if err != nil {
		return "", fmt.Errorf("headscale preauthkeys create 失败：%w", err)
	}
	return parsePreauthKey(out)
}

func parsePreauthKey(out []byte) (string, error) {
	body := bytes.TrimSpace(jsonPart(out))
	var v struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(body, &v); err == nil && preauthKeyRe.MatchString(v.Key) {
		return v.Key, nil
	}
	// Plain output: the key is the last line.
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if k := strings.TrimSpace(lines[len(lines)-1]); preauthKeyRe.MatchString(k) {
		return k, nil
	}
	return "", errors.New("未能从 headscale 输出中解析出预授权密钥")
}

// preauthKeyRe matches Tailscale (tskey-auth-…) and Headscale (hex / hskey-auth-…) pre-auth keys.
var preauthKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,200}$`)
