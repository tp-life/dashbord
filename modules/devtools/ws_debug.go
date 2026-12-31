// WebSocket 调试会话只转发当前连接的运行态事件，不写入同步或备份。
package devtools

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/tp-life/workbench/httpx"
)

const (
	// wsMaxMessage bounds one message in either direction.
	wsMaxMessage = 4 << 20
	wsCloseWait  = 5 * time.Second
)

// wsCommand is what the browser sends over the session socket. The first one must be "connect";
// the request travels in it rather than in the URL so that secrets stay out of logs.
type wsCommand struct {
	Type    string          `json:"type"` // connect | send | ping | close
	Request DevtoolsRequest `json:"request"`
	EnvID   string          `json:"env_id"`
	Format  string          `json:"format"` // text | json | hex | base64
	Data    string          `json:"data"`
	Code    int             `json:"code"`
	Reason  string          `json:"reason"`
}

// wsEvent is what the browser receives. Type: open | message | ping | pong | closed | error.
type wsEvent struct {
	Type        string              `json:"type"`
	At          int64               `json:"at"`            // unix ms
	Dir         string              `json:"dir,omitempty"` // in | out
	Binary      bool                `json:"binary,omitempty"`
	Data        string              `json:"data,omitempty"` // base64 when Binary
	Size        int                 `json:"size,omitempty"`
	Status      string              `json:"status,omitempty"`
	Headers     map[string][]string `json:"headers,omitempty"`
	Subprotocol string              `json:"subprotocol,omitempty"`
	DurationMs  int64               `json:"duration_ms,omitempty"`
	Code        int                 `json:"code,omitempty"`
	Reason      string              `json:"reason,omitempty"`
	Error       string              `json:"error,omitempty"`
	MissingVars []string            `json:"missing_vars,omitempty"`
}

// handshakeHeaders are written by the dialer itself; sending them twice is an error.
var handshakeHeaders = []string{"Upgrade", "Connection", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions", "Sec-Websocket-Protocol"}

// wsUpgrader enforces the same-origin policy on browser debugger sessions.
var wsUpgrader = websocket.Upgrader{
	CheckOrigin: httpx.CheckSameOrigin,
}

// handleWSSession 在浏览器和目标之间中继一个调试会话。w（http.ResponseWriter）用于升级连接，
// r（*http.Request）携带握手请求。无返回值，握手或命令错误通过事件报告，断开时释放两端连接。
func (m *Module) handleWSSession(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(2 * wsMaxMessage)
	// emit 将 ev（wsEvent）写入面板，返回写入错误。只有会话主协程能调用它，
	// 这样发送成功和记录出站事件之间不会插入目标的快速回显。限时写入避免慢客户端永久占用会话。
	emit := func(ev wsEvent) error {
		ev.At = time.Now().UnixMilli()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(ev)
	}

	var first wsCommand
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	if err := conn.ReadJSON(&first); err != nil || first.Type != "connect" {
		_ = emit(wsEvent{Type: "error", Error: "缺少连接参数"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	// 连接目标期间也要感知面板断开，以便取消正在进行的握手。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmds := make(chan wsCommand)
	// 命令读取协程无参数、无返回值。读取失败时取消会话，主协程退出时放弃尚未交付的命令。
	go func() {
		defer cancel()
		for {
			var c wsCommand
			if conn.ReadJSON(&c) != nil {
				return
			}
			select {
			case cmds <- c:
			case <-ctx.Done():
				return
			}
		}
	}()

	first.Request.Kind = DevtoolsKindWS
	first.Request.Method = "WS"
	sc, err := m.prepare(ctx, first.Request, first.EnvID)
	if err != nil {
		_ = emit(wsEvent{Type: "error", Error: err.Error()})
		return
	}
	t0 := time.Now()
	target, open, err := dialWS(sc)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		code := 0
		if open != nil {
			code = open.Code
		} else {
			open = &wsEvent{}
		}
		if ctx.Err() != nil {
			err = errors.New("已取消")
		}
		m.addHistory(sc.req, code, 0, ms, err.Error())
		open.Type, open.Error, open.DurationMs = "error", err.Error(), ms
		_ = emit(*open)
		return
	}
	defer target.Close()
	m.addHistory(sc.req, http.StatusSwitchingProtocols, 0, ms, "")
	open.DurationMs = ms
	if emit(*open) != nil {
		return
	}

	// 目标读取协程只提交事件，由主循环按顺序写入面板。无缓冲通道限制大帧积压，
	// 主循环退出时通过 ctx 解除等待，避免关闭连接后读取协程仍阻塞在发送上。
	incoming := make(chan wsEvent)
	// forward 投递 ev（wsEvent），成功返回 nil，会话已结束时返回取消原因。
	forward := func(ev wsEvent) error {
		select {
		case incoming <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	target.SetReadLimit(wsMaxMessage)
	// 目标发来 ping 时用原始 data（string）限时应答，返回控制帧写入或事件投递错误。
	// 已发送关闭帧时不再需要应答。先回复目标，避免面板背压拖延心跳。
	target.SetPingHandler(func(data string) error {
		err := target.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(5*time.Second))
		if err != nil && !errors.Is(err, websocket.ErrCloseSent) {
			return err
		}
		return forward(wsEvent{Type: "ping", Dir: "in", Data: data})
	})
	// 将目标的 pong 载荷 data（string）交给主循环，会话结束时返回取消错误。
	target.SetPongHandler(func(data string) error {
		return forward(wsEvent{Type: "pong", Dir: "in", Data: data})
	})

	// 目标读取协程无参数、无返回值。读失败时将关闭原因作为最后一个事件交给主循环。
	go func() {
		for {
			mt, data, err := target.ReadMessage()
			if err != nil {
				_ = forward(closeEvent(err))
				return
			}
			ev := wsEvent{Type: "message", Dir: "in", Size: len(data)}
			if mt == websocket.BinaryMessage || !utf8.Valid(data) {
				ev.Binary, ev.Data = true, base64.StdEncoding.EncodeToString(data)
			} else {
				ev.Data = string(data)
			}
			if forward(ev) != nil {
				return
			}
		}
	}()

	var tick <-chan time.Time
	if sec := sc.req.WS; sec != nil && sec.PingSec > 0 {
		t := time.NewTicker(time.Duration(sec.PingSec) * time.Second)
		defer t.Stop()
		tick = t.C
	}
	// ping 无参数、无返回值。自动和手动心跳共用五秒写入上限，仅在目标写入成功后记录发送。
	ping := func() {
		if err := target.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err == nil {
			_ = emit(wsEvent{Type: "ping", Dir: "out"})
		}
	}
	for {
		select {
		case <-ctx.Done():
			_ = target.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, ""), time.Now().Add(time.Second))
			return
		case ev := <-incoming:
			// 关闭原因必须先送达面板，再退出会话并释放连接。
			if emit(ev) != nil || ev.Type == "closed" {
				return
			}
		case <-tick:
			ping()
		case c := <-cmds:
			switch c.Type {
			case "ping":
				ping()
			case "close":
				msg, err := closeMessage(c.Code, c.Reason)
				if err != nil {
					_ = emit(wsEvent{Type: "error", Error: err.Error()})
					continue
				}
				_ = target.WriteControl(websocket.CloseMessage, msg, time.Now().Add(wsCloseWait))
				// 等待对端返回关闭帧，超过握手时限由读取协程报告关闭原因。
				_ = target.SetReadDeadline(time.Now().Add(wsCloseWait))
			case "send":
				ev, mt, data, err := encodeWSMessage(c, sc.vars)
				if err == nil {
					_ = target.SetWriteDeadline(time.Now().Add(30 * time.Second))
					err = target.WriteMessage(mt, data)
				}
				if err != nil {
					_ = emit(wsEvent{Type: "error", Error: "发送失败：" + err.Error()})
					continue
				}
				// 仅记录已写入目标的消息。返回主循环前先交付发送记录，回显才有机会出队。
				if emit(ev) != nil {
					return
				}
			}
		}
	}
}

// dialWS opens the target connection. When the server refuses the handshake the event carries its
// status, headers and the beginning of the body.
func dialWS(sc sendContext) (*websocket.Conn, *wsEvent, error) {
	res, err := resolveRequest(sc.req, sc.colAuth, sc.colHeaders, sc.vars)
	if err != nil {
		return nil, nil, err
	}
	rt, err := buildRoute(sc.ctx, sc.req.Options, sc.proxyURL, res.URL.Hostname())
	if err != nil {
		return nil, nil, err
	}
	for _, h := range handshakeHeaders {
		res.Header.Del(h)
	}
	d := websocket.Dialer{
		TLSClientConfig: rt.TLS, Proxy: rt.Proxy, NetDialContext: rt.Dial,
		HandshakeTimeout: requestTimeout(sc.req.Options), EnableCompression: true,
	}
	if sc.req.WS != nil {
		for _, p := range sc.req.WS.Subprotocols {
			p, _ = SubstituteVars(strings.TrimSpace(p), sc.vars)
			if p != "" {
				d.Subprotocols = append(d.Subprotocols, p)
			}
		}
	}
	conn, resp, err := d.DialContext(sc.ctx, res.URL.String(), res.Header)
	if err != nil {
		if resp == nil {
			return nil, &wsEvent{MissingVars: res.Missing}, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode != http.StatusSwitchingProtocols {
			err = fmt.Errorf("服务器拒绝了握手：%s", resp.Status)
		}
		return nil, &wsEvent{Status: resp.Status, Code: resp.StatusCode, Headers: resp.Header, Data: strings.ToValidUTF8(string(body), "\ufffd"), MissingVars: res.Missing}, err
	}
	return conn, &wsEvent{Type: "open", Status: resp.Status, Headers: resp.Header, Subprotocol: conn.Subprotocol(), MissingVars: res.Missing}, nil
}

func closeEvent(err error) wsEvent {
	var ce *websocket.CloseError
	switch {
	case errors.As(err, &ce):
		return wsEvent{Type: "closed", Code: ce.Code, Reason: ce.Text}
	case errors.Is(err, websocket.ErrReadLimit):
		return wsEvent{Type: "closed", Code: websocket.CloseMessageTooBig, Error: "收到超过 4 MB 的消息，已断开"}
	}
	return wsEvent{Type: "closed", Code: websocket.CloseAbnormalClosure, Error: err.Error()}
}

func closeMessage(code int, reason string) ([]byte, error) {
	if code == 0 {
		code = websocket.CloseNormalClosure
	}
	// Codes an endpoint may send (RFC 6455 §7.4); 1004-1006 and 1015 never appear on the wire.
	if !(code >= 1000 && code <= 1014 && code != 1004 && code != 1005 && code != 1006) && !(code >= 3000 && code <= 4999) {
		return nil, fmt.Errorf("关闭码 %d 不能使用，请填写 1000 或 3000–4999", code)
	}
	if len(reason) > 123 {
		return nil, errors.New("关闭原因最多 123 字节")
	}
	return websocket.FormatCloseMessage(code, reason), nil
}

func encodeWSMessage(c wsCommand, vars map[string]string) (wsEvent, int, []byte, error) {
	text, missing := SubstituteVars(c.Data, vars)
	ev := wsEvent{Type: "message", Dir: "out", MissingVars: missing}
	mt, data := websocket.TextMessage, []byte(text)
	compact := strings.Join(strings.Fields(text), "")
	var err error
	switch c.Format {
	case "hex":
		mt = websocket.BinaryMessage
		if data, err = hex.DecodeString(compact); err != nil {
			return ev, 0, nil, errors.New("不是有效的十六进制数据")
		}
	case "base64":
		mt = websocket.BinaryMessage
		if data, err = base64.StdEncoding.DecodeString(compact); err != nil {
			return ev, 0, nil, errors.New("不是有效的 Base64 数据")
		}
	case "json":
		if !json.Valid(data) {
			return ev, 0, nil, errors.New("不是有效的 JSON（要原样发送请选「文本」）")
		}
	}
	if len(data) > wsMaxMessage {
		return ev, 0, nil, errors.New("单条消息不能超过 4 MB")
	}
	ev.Size = len(data)
	if ev.Binary = mt == websocket.BinaryMessage; ev.Binary {
		ev.Data = base64.StdEncoding.EncodeToString(data)
	} else {
		ev.Data = string(data)
	}
	return ev, mt, data, nil
}
