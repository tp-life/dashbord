package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RuntimeInfo is written to <datadir>/runtime.json while Dashbord is running so `dashbord mcp-stdio`
// can auto-discover the local HTTP port without touching the locked SQLite database.
type RuntimeInfo struct {
	URL       string `json:"url"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

// WriteRuntimeInfo persists the local listening URL for mcp-stdio discovery.
func WriteRuntimeInfo(dataDir, listenAddr string) func() {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(listenAddr) == "" {
		return func() {}
	}
	url := normalizeListenURL(listenAddr)
	path := filepath.Join(dataDir, "runtime.json")
	b, err := json.MarshalIndent(RuntimeInfo{
		URL:       url,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
	return func() {
		_ = os.Remove(path)
	}
}

func normalizeListenURL(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/")
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	} else if strings.HasPrefix(addr, "0.0.0.0:") {
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	return "http://" + addr
}

// RunStdioBridge implements `dashbord mcp-stdio`, forwarding newline-delimited JSON-RPC messages
// between stdin/stdout and the running Dashbord instance's /api/mcp Streamable HTTP endpoint.
func RunStdioBridge(ctx context.Context, dataDir string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp-stdio", flag.ContinueOnError)
	fs.SetOutput(stderr)
	urlFlag := fs.String("url", strings.TrimSpace(os.Getenv("DASHBORD_URL")), "Dashbord base URL (auto-discovered from <datadir>/runtime.json if omitted)")
	tokenFlag := fs.String("token", strings.TrimSpace(os.Getenv("DASHBORD_TOKEN")), "MCP scoped API token (dbt_...)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	token := strings.TrimSpace(*tokenFlag)
	if token == "" {
		return errors.New("缺少 MCP 令牌：请通过 --token dbt_... 或环境变量 DASHBORD_TOKEN 传入在「设置 › MCP 接入」签发的令牌")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(*urlFlag), "/")
	if baseURL == "" {
		infoPath := filepath.Join(dataDir, "runtime.json")
		raw, err := os.ReadFile(infoPath)
		if err != nil {
			return fmt.Errorf("未发现运行中的本机 Dashbord 实例（无法读取 %s），请先启动 Dashbord 或显式传入 --url", infoPath)
		}
		var info RuntimeInfo
		if err := json.Unmarshal(raw, &info); err != nil || info.URL == "" {
			return fmt.Errorf("无法解析 %s 中的本机地址，请显式传入 --url", infoPath)
		}
		baseURL = strings.TrimRight(info.URL, "/")
	}
	endpoint := baseURL
	if !strings.HasSuffix(endpoint, "/api/mcp") {
		endpoint += "/api/mcp"
	}

	client := &http.Client{Timeout: 60 * time.Second}
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var sessionID string

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}

		resp, err := client.Do(req)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "mcp-stdio forward error: %v\n", err)
			continue
		}
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			sessionID = sid
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		if strings.Contains(ct, "text/event-stream") {
			for _, evLine := range strings.Split(string(body), "\n") {
				evLine = strings.TrimSpace(evLine)
				if strings.HasPrefix(evLine, "data:") {
					payload := strings.TrimSpace(strings.TrimPrefix(evLine, "data:"))
					if payload != "" {
						_, _ = fmt.Fprintln(stdout, payload)
					}
				}
			}
			continue
		}
		_, _ = fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
	}
	return scanner.Err()
}
