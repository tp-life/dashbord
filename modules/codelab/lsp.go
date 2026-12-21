package codelab

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// lspClient speaks the language server protocol with a child process over its standard streams.
type lspClient struct {
	cmd *exec.Cmd
	in  io.WriteCloser

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int
	pending map[int]chan lspMessage
	done    chan struct{} // closed when the process is gone

	// config answers workspace/configuration, for every section asked.
	config any
}

type lspMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

const maxLSPMessage = 64 << 20

var errLSPGone = errors.New("语言服务已退出，请重试")

func startLSP(cmd *exec.Cmd, config any) (*lspClient, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &lspClient{cmd: cmd, in: in, pending: map[int]chan lspMessage{}, done: make(chan struct{}), config: config}
	go func() {
		c.read(bufio.NewReaderSize(out, 64<<10))
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		close(c.done)
	}()
	return c, nil
}

func (c *lspClient) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *lspClient) close() {
	_ = c.cmd.Process.Kill()
	<-c.done
}

func (c *lspClient) read(r *bufio.Reader) {
	for {
		size := -1
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, "Content-Length") {
				size, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		if size < 0 || size > maxLSPMessage {
			return
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		var msg lspMessage
		if json.Unmarshal(body, &msg) != nil {
			continue
		}
		switch {
		case msg.Method != "" && len(msg.ID) > 0:
			// Answered apart from reading: a full pipe must not stop both sides.
			go c.answer(msg)
		case msg.Method == "":
			id, _ := strconv.Atoi(string(msg.ID))
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
}

func (c *lspClient) answer(req lspMessage) {
	var result any
	if req.Method == "workspace/configuration" {
		var p struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(req.Params, &p)
		list := make([]any, len(p.Items))
		for i := range list {
			list[i] = c.config
		}
		result = list
	}
	_ = c.send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func (c *lspClient) send(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

func (c *lspClient) notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) call(ctx context.Context, method string, params, out any) error {
	ch := make(chan lspMessage, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		forget()
		return errLSPGone
	}
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return errors.New(msg.Error.Message)
		}
		if out == nil || len(msg.Result) == 0 {
			return nil
		}
		return json.Unmarshal(msg.Result, out)
	case <-c.done:
		return errLSPGone
	case <-ctx.Done():
		forget()
		_ = c.notify("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	}
}
