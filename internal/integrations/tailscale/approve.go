package tailscale

// Approving a pending Headscale login from dashbord: run `headscale nodes register` on the machine
// that hosts Headscale (this machine, or a managed host over SSH) instead of copying the command.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"dashbord/internal/connector"
	"dashbord/internal/httpx"
)

type approveInput struct {
	Target     string `json:"target"` // "local" or "host:<id>": where Headscale runs
	User       string `json:"user"`
	CreateUser bool   `json:"create_user"`
}

// errUserMissing means the Headscale user does not exist and creation was not requested.
var errUserMissing = errors.New("headscale user missing")

// handleApprove: POST /approve registers the pending node on the Headscale server.
// A missing user answers 200 {ok:false, need_create:true} so the UI can ask before creating it.
func (t *Integration) handleApprove(w http.ResponseWriter, r *http.Request) {
	var in approveInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	in.User = strings.TrimSpace(in.User)
	in.Target = strings.TrimSpace(in.Target)
	if !headscaleUserRe.MatchString(in.User) {
		fail(w, http.StatusBadRequest, errors.New("请填写 Headscale 用户名（字母、数字以及 . _ @ + -）"))
		return
	}
	if in.Target == "" {
		fail(w, http.StatusBadRequest, errors.New("请选择 Headscale 所在的机器"))
		return
	}
	ex, err := connector.ResolveExecutor(in.Target, t.st, t.local)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	// The key comes from this device's own status, never from the request.
	c, err := t.cliFor(t.config())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	raw, err := c.status(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	key := headscaleRegisterKey(raw.AuthURL)
	if key == "" {
		fail(w, http.StatusConflict, errors.New("当前没有等待批准的 Headscale 登录，请先获取登录链接"))
		return
	}

	// Remember where Headscale runs and the user, so the next approval is one click.
	_ = t.saveSetting("headscale_host", in.Target)
	_ = t.saveSetting("headscale_user", in.User)

	msg, err := approveNode(ctx, ex, key, in.User, in.CreateUser)
	if errors.Is(err, errUserMissing) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "need_create": true, "message": fmt.Sprintf("Headscale 上不存在用户 %s", in.User)})
		return
	}
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

type hsRunner func(args ...string) ([]byte, error)

func approveNode(ctx context.Context, ex connector.Executor, key, user string, create bool) (string, error) {
	hs := hsRunner(func(args ...string) ([]byte, error) {
		return ex.Run(ctx, cmdkit.Cmd{Name: "headscale", Args: args, Sudo: true})
	})
	id, found, err := findHeadscaleUser(hs, user)
	if err != nil {
		return "", fmt.Errorf("无法在 %s 上执行 headscale：%w", ex.Where(), err)
	}
	created := false
	if !found {
		if !create {
			return "", errUserMissing
		}
		if _, err := hs("users", "create", user); err != nil {
			return "", fmt.Errorf("创建 Headscale 用户 %s 失败：%w", user, err)
		}
		created = true
		if id, _, err = findHeadscaleUser(hs, user); err != nil {
			id = ""
		}
	}
	// Headscale versions differ on whether --user takes the name or the numeric ID: try the name,
	// then the ID.
	_, err = hs("nodes", "register", "--key", key, "--user", user)
	if err != nil && id != "" && id != user {
		if _, err2 := hs("nodes", "register", "--key", key, "--user", id); err2 == nil {
			err = nil
		}
	}
	if err != nil {
		return "", fmt.Errorf("headscale nodes register 失败：%w", err)
	}
	msg := fmt.Sprintf("已在 %s 上批准设备（用户 %s）", ex.Where(), user)
	if created {
		msg = fmt.Sprintf("已在 %s 上创建用户 %s 并批准设备", ex.Where(), user)
	}
	return msg, nil
}

// findHeadscaleUser looks the user up by name (or e-mail) in `headscale users list -o json`.
func findHeadscaleUser(hs hsRunner, name string) (id string, found bool, err error) {
	out, err := hs("users", "list", "-o", "json")
	if err != nil {
		return "", false, err
	}
	return parseHeadscaleUsers(out, name)
}

func parseHeadscaleUsers(out []byte, name string) (string, bool, error) {
	body := bytes.TrimSpace(jsonPart(out))
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return "", false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var users []map[string]any
	if err := dec.Decode(&users); err != nil {
		return "", false, fmt.Errorf("解析 headscale users list 失败：%w", err)
	}
	for _, u := range users {
		if str(u["name"]) == name || str(u["email"]) == name {
			return str(u["id"]), true, nil
		}
	}
	return "", false, nil
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
