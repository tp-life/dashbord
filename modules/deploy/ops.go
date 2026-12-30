package deploy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"dashbord/modules/hostkit/sshkit"
)

type OpsPort struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    string `json:"port"`
	Process string `json:"process"`
	PID     string `json:"pid"`
}

type OpsProcess struct {
	PID     string  `json:"pid"`
	User    string  `json:"user"`
	CPU     float64 `json:"cpu"`
	Mem     float64 `json:"mem"`
	RSSKB   int64   `json:"rss_kb"`
	Command string  `json:"command"`
}

type OpsContainer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
	Ports  string `json:"ports"`
}

type OpsService struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // systemd | launchd
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	Description string `json:"description"`
}

type OpsMeta struct {
	OSFamily    string `json:"os_family"`
	Uptime      string `json:"uptime"`
	LoadAvg     string `json:"load_avg"`
	HasDocker   bool   `json:"has_docker"`
	HasSystemd  bool   `json:"has_systemd"`
	HasLaunchd  bool   `json:"has_launchd"`
	SudoUsed    bool   `json:"sudo_used"`
	CollectedAt string `json:"collected_at"`
}

type OpsSnapshot struct {
	Meta       OpsMeta        `json:"meta"`
	Ports      []OpsPort      `json:"ports"`
	Processes  []OpsProcess   `json:"processes"`
	Containers []OpsContainer `json:"containers"`
	Services   []OpsService   `json:"services"`
}

const opsSnapshotScript = `
export LC_ALL=C
export PATH="$PATH:/usr/local/sbin:/usr/local/bin:/opt/homebrew/sbin:/opt/homebrew/bin"
KERNEL=$(uname -s)
echo "===META==="
if [ "$KERNEL" = "Darwin" ]; then
  echo "OS=darwin"
  echo "UPTIME=$(uptime | sed -E 's/.* up +//; s/, +[0-9]+ users?.*//; s/, +load average.*//')"
  echo "LOAD=$(sysctl -n vm.loadavg 2>/dev/null | tr -d '{}')"
  echo "HAS_SYSTEMD=0"
  echo "HAS_LAUNCHD=1"
else
  echo "OS=linux"
  echo "UPTIME=$(uptime -p 2>/dev/null || uptime | awk -F'up ' '{print $2}' | awk -F',' '{print $1}')"
  echo "LOAD=$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
  if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then echo "HAS_SYSTEMD=1"; else echo "HAS_SYSTEMD=0"; fi
  echo "HAS_LAUNCHD=0"
fi
if command -v docker >/dev/null 2>&1; then echo "HAS_DOCKER=1"; else echo "HAS_DOCKER=0"; fi

echo "===PORTS==="
if [ "$KERNEL" = "Darwin" ]; then
  if command -v lsof >/dev/null 2>&1; then
    lsof -nP -iTCP -sTCP:LISTEN 2>/dev/null | awk 'NR>1 {print "tcp|"$9"|"$1"|"$2}'
  fi
else
  if command -v ss >/dev/null 2>&1; then
    ss -tulpnH 2>/dev/null | awk '{print $1"|"$5"|"$7}'
  elif command -v netstat >/dev/null 2>&1; then
    netstat -tulpn 2>/dev/null | awk 'NR>2 {print $1"|"$4"|"$7}'
  fi
fi

echo "===PROCS==="
if [ "$KERNEL" = "Darwin" ]; then
  ps -axo pid,user,pcpu,pmem,rss,comm 2>/dev/null | awk 'NR>1' | sort -k3 -rn | head -n 30
else
  ps -eo pid=,user=,pcpu=,pmem=,rss=,args= --sort=-pcpu 2>/dev/null | head -n 30
fi

echo "===DOCKER==="
if command -v docker >/dev/null 2>&1; then
  docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}' 2>/dev/null || true
fi

echo "===SERVICES==="
if [ "$KERNEL" = "Darwin" ]; then
  launchctl list 2>/dev/null | awk 'NR>1 {print $1"|"$2"|"$3}' | head -n 120
elif command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl list-units --type=service --all --no-legend --no-pager 2>/dev/null | head -n 150
fi
`

var (
	ssProcRe    = regexp.MustCompile(`"([^"]+)"`)
	ssPidRe     = regexp.MustCompile(`pid=(\d+)`)
	opsTargetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@:-]{0,127}$`)
)

func isValidOpsTarget(name string) bool {
	return opsTargetRe.MatchString(name) && !strings.Contains(name, "..")
}

// ParseOpsSnapshot parses stdout of opsSnapshotScript into structured sections.
func ParseOpsSnapshot(out string, sudoUsed bool) OpsSnapshot {
	snap := OpsSnapshot{
		Meta: OpsMeta{
			SudoUsed:    sudoUsed,
			CollectedAt: time.Now().UTC().Format(time.RFC3339),
		},
		Ports:      []OpsPort{},
		Processes:  []OpsProcess{},
		Containers: []OpsContainer{},
		Services:   []OpsService{},
	}

	section := ""
	seenPorts := map[string]bool{}
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "===META===", "===PORTS===", "===PROCS===", "===DOCKER===", "===SERVICES===":
			section = trimmed
			continue
		}
		if trimmed == "" {
			continue
		}

		switch section {
		case "===META===":
			if idx := strings.IndexByte(trimmed, '='); idx > 0 {
				k := trimmed[:idx]
				v := strings.TrimSpace(trimmed[idx+1:])
				switch k {
				case "OS":
					snap.Meta.OSFamily = v
				case "UPTIME":
					snap.Meta.Uptime = v
				case "LOAD":
					snap.Meta.LoadAvg = v
				case "HAS_DOCKER":
					snap.Meta.HasDocker = v == "1"
				case "HAS_SYSTEMD":
					snap.Meta.HasSystemd = v == "1"
				case "HAS_LAUNCHD":
					snap.Meta.HasLaunchd = v == "1"
				}
			}

		case "===PORTS===":
			parts := strings.Split(trimmed, "|")
			if snap.Meta.OSFamily == "darwin" && len(parts) >= 4 {
				proto := parts[0]
				addrPort := parts[1]
				proc := parts[2]
				pid := parts[3]
				addr, port := splitAddrPort(addrPort)
				key := proto + "|" + addr + "|" + port + "|" + pid
				if port != "" && !seenPorts[key] {
					seenPorts[key] = true
					snap.Ports = append(snap.Ports, OpsPort{Proto: proto, Address: addr, Port: port, Process: proc, PID: pid})
				}
			} else if len(parts) >= 2 {
				proto := strings.ToLower(parts[0])
				addr, port := splitAddrPort(parts[1])
				proc, pid := "", ""
				if len(parts) >= 3 {
					extra := parts[2]
					if m := ssProcRe.FindStringSubmatch(extra); len(m) > 1 {
						proc = m[1]
					}
					if m := ssPidRe.FindStringSubmatch(extra); len(m) > 1 {
						pid = m[1]
					}
					// Fallback for netstat format: "1234/nginx"
					if proc == "" && strings.Contains(extra, "/") {
						sp := strings.SplitN(extra, "/", 2)
						pid = strings.TrimSpace(sp[0])
						proc = strings.TrimSpace(sp[1])
					}
				}
				key := proto + "|" + addr + "|" + port + "|" + pid
				if port != "" && !seenPorts[key] {
					seenPorts[key] = true
					snap.Ports = append(snap.Ports, OpsPort{Proto: proto, Address: addr, Port: port, Process: proc, PID: pid})
				}
			}

		case "===PROCS===":
			fields := strings.Fields(trimmed)
			if len(fields) >= 6 {
				cpu, _ := strconv.ParseFloat(fields[2], 64)
				mem, _ := strconv.ParseFloat(fields[3], 64)
				rss, _ := strconv.ParseInt(fields[4], 10, 64)
				cmd := strings.Join(fields[5:], " ")
				if runes := []rune(cmd); len(runes) > 160 {
					cmd = string(runes[:160]) + "…"
				}
				snap.Processes = append(snap.Processes, OpsProcess{
					PID:     fields[0],
					User:    fields[1],
					CPU:     cpu,
					Mem:     mem,
					RSSKB:   rss,
					Command: cmd,
				})
			}

		case "===DOCKER===":
			parts := strings.SplitN(trimmed, "|", 6)
			if len(parts) >= 5 {
				ports := ""
				if len(parts) >= 6 {
					ports = parts[5]
				}
				snap.Containers = append(snap.Containers, OpsContainer{
					ID:     parts[0],
					Name:   parts[1],
					Image:  parts[2],
					State:  parts[3],
					Status: parts[4],
					Ports:  ports,
				})
			}

		case "===SERVICES===":
			if snap.Meta.OSFamily == "darwin" {
				parts := strings.SplitN(trimmed, "|", 3)
				if len(parts) == 3 {
					pid, exitCode, label := parts[0], parts[1], parts[2]
					active := "inactive"
					sub := "stopped"
					if pid != "-" && pid != "" {
						active = "active"
						sub = "running (pid " + pid + ")"
					} else if exitCode != "0" && exitCode != "-" {
						active = "failed"
						sub = "exit " + exitCode
					}
					snap.Services = append(snap.Services, OpsService{
						Name:        label,
						Kind:        "launchd",
						LoadState:   "loaded",
						ActiveState: active,
						SubState:    sub,
					})
				}
			} else {
				// systemctl list-units --no-legend may prefix failed rows with a bullet/glyph.
				clean := strings.TrimLeft(trimmed, "●* ")
				fields := strings.Fields(clean)
				if len(fields) >= 4 {
					desc := ""
					if len(fields) > 4 {
						desc = strings.Join(fields[4:], " ")
					}
					snap.Services = append(snap.Services, OpsService{
						Name:        fields[0],
						Kind:        "systemd",
						LoadState:   fields[1],
						ActiveState: fields[2],
						SubState:    fields[3],
						Description: desc,
					})
				}
			}
		}
	}

	// Sort ports numerically by port number then proto.
	sort.Slice(snap.Ports, func(i, j int) bool {
		pi, _ := strconv.Atoi(snap.Ports[i].Port)
		pj, _ := strconv.Atoi(snap.Ports[j].Port)
		if pi != pj {
			return pi < pj
		}
		return snap.Ports[i].Proto < snap.Ports[j].Proto
	})

	// Prioritize failed -> running -> other services so operators see issues first.
	svcRank := func(s OpsService) int {
		switch s.ActiveState {
		case "failed":
			return 0
		case "active":
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(snap.Services, func(i, j int) bool {
		ri, rj := svcRank(snap.Services[i]), svcRank(snap.Services[j])
		if ri != rj {
			return ri < rj
		}
		return snap.Services[i].Name < snap.Services[j].Name
	})

	return snap
}

func splitAddrPort(s string) (string, string) {
	s = strings.TrimSpace(s)
	idx := strings.LastIndex(s, ":")
	if idx < 0 {
		return s, ""
	}
	addr := strings.Trim(s[:idx], "[]")
	port := s[idx+1:]
	return addr, port
}

// GET /api/hosts/{id}/ops/snapshot
func (s *Server) handleHostOpsSnapshot(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	var out string
	sudoUsed := false
	if sOut, sErr := client.RunSudo(opsSnapshotScript); sErr == nil && strings.Contains(sOut, "===META===") {
		out = sOut
		sudoUsed = true
	}
	if out == "" {
		var runErr error
		out, runErr = client.RunPOSIXScript(opsSnapshotScript)
		if runErr != nil && !strings.Contains(out, "===META===") {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("拉取运维快照失败: %w", runErr))
			return
		}
	}

	writeJSON(w, http.StatusOK, ParseOpsSnapshot(out, sudoUsed))
}

// handleHostOpsService 接收 w（响应）与 r（主机服务控制请求），无返回值。非法目标或连接失败时返回对应错误，停服失败也保留撤权。
func (s *Server) handleHostOpsService(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Kind   string `json:"kind"`   // systemd | docker | launchd
		Name   string `json:"name"`   // service unit / container name / launchd label
		Action string `json:"action"` // start | stop | restart
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	name := strings.TrimSpace(body.Name)
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if !isValidOpsTarget(name) {
		writeErr(w, http.StatusBadRequest, errors.New("服务或容器名称不合法"))
		return
	}
	if action != "start" && action != "stop" && action != "restart" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不支持的操作: %s", action))
		return
	}

	// 运维页可直接停止同一受管服务，先撤权并等待已发出的自动命令，再执行手动操作。
	if kind == "systemd" && (action == "stop" || action == "restart") {
		finish := s.recovery.interrupt("", recoveryUnit{hostID, strings.TrimSuffix(name, ".service")})
		defer finish()
		defer s.notifyInspection()
	}
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	var cmd string
	switch kind {
	case "systemd":
		cmd = fmt.Sprintf("systemctl %s %s", action, sshkit.ShellQuote(name))
	case "docker":
		cmd = fmt.Sprintf("docker %s %s", action, sshkit.ShellQuote(name))
	case "launchd":
		label := "system/" + name
		switch action {
		case "start":
			cmd = fmt.Sprintf("launchctl kickstart %s", sshkit.ShellQuote(label))
		case "restart":
			cmd = fmt.Sprintf("launchctl kickstart -k %s", sshkit.ShellQuote(label))
		case "stop":
			cmd = fmt.Sprintf("launchctl kill SIGTERM %s", sshkit.ShellQuote(label))
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不支持的服务类型: %s", kind))
		return
	}

	out, runErr := client.RunSudo(cmd)
	if runErr != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = runErr.Error()
		}
		writeErr(w, http.StatusBadRequest, fmt.Errorf("执行 %s %s 失败: %s", name, action, msg))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"output": strings.TrimSpace(out),
	})
}

// GET /api/hosts/{id}/ops/logs?kind=systemd|docker|launchd|system&target=...&lines=150
func (s *Server) handleHostOpsLogs(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	q := r.URL.Query()
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))
	if kind == "" {
		kind = "system"
	}
	target := strings.TrimSpace(q.Get("target"))
	lines, _ := strconv.Atoi(q.Get("lines"))
	if lines <= 0 {
		lines = 150
	}
	if lines < 10 {
		lines = 10
	}
	if lines > 1000 {
		lines = 1000
	}

	if kind != "system" && !isValidOpsTarget(target) {
		writeErr(w, http.StatusBadRequest, errors.New("缺少或非法的日志目标名称"))
		return
	}

	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	var cmd string
	switch kind {
	case "systemd":
		cmd = fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>&1", sshkit.ShellQuote(target), lines)
	case "docker":
		cmd = fmt.Sprintf("docker logs --tail %d %s 2>&1", lines, sshkit.ShellQuote(target))
	case "launchd":
		short := strings.TrimPrefix(target, "com.dashbord.")
		cmd = fmt.Sprintf("if [ -f /var/log/dashbord/%s.log ]; then tail -n %d /var/log/dashbord/%s.log; else log show --last 20m --style compact 2>/dev/null | grep -F -- %s | tail -n %d; fi",
			sshkit.ShellQuote(short), lines, sshkit.ShellQuote(short), sshkit.ShellQuote(target), lines)
	case "system":
		if host.IsDarwin() {
			cmd = fmt.Sprintf("log show --last 15m --style compact 2>/dev/null | tail -n %d", lines)
		} else {
			cmd = fmt.Sprintf("if command -v journalctl >/dev/null 2>&1; then journalctl -n %d --no-pager 2>&1; elif [ -r /var/log/syslog ]; then tail -n %d /var/log/syslog; elif [ -r /var/log/messages ]; then tail -n %d /var/log/messages; else echo '未找到系统日志源'; fi", lines, lines, lines)
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不支持的日志类型: %s", kind))
		return
	}

	out, runErr := client.RunSudo(cmd)
	if runErr != nil {
		// Always fall back to non-sudo when sudo fails (e.g. sudo -n prints password-required to stderr).
		if alt, altErr := client.Run(cmd); altErr == nil {
			out = alt
		} else {
			msg := strings.TrimSpace(alt)
			if msg == "" {
				msg = strings.TrimSpace(out)
			}
			if msg == "" {
				msg = runErr.Error()
			}
			writeErr(w, http.StatusBadRequest, fmt.Errorf("读取日志失败: %s", msg))
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"kind":    kind,
		"target":  target,
		"lines":   lines,
		"content": out,
	})
}

// POST /api/hosts/{id}/ops/action
func (s *Server) handleHostOpsAction(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Action  string `json:"action"` // reboot | docker_prune | journal_vacuum
		Confirm bool   `json:"confirm"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "reboot" && !body.Confirm {
		writeErr(w, http.StatusBadRequest, errors.New("重启机器需要明确确认 (confirm=true)"))
		return
	}

	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 15*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	var cmd string
	switch action {
	case "reboot":
		// Defer reboot by 1s in a detached subshell so the SSH reply completes cleanly.
		cmd = "nohup sh -c 'sleep 1 && (systemctl reboot || reboot)' >/dev/null 2>&1 &\necho '已下发重启指令，机器将在 1 秒后开始重启'"
	case "docker_prune":
		cmd = "command -v docker >/dev/null 2>&1 || { echo '未安装 Docker' >&2; exit 1; }\ndocker system prune -f"
	case "journal_vacuum":
		if host.IsDarwin() {
			cmd = "echo 'macOS 使用系统统一日志 (unified logging)，由系统自动回收；无 systemd journal 需手动清理'"
		} else {
			cmd = "command -v journalctl >/dev/null 2>&1 || { echo '未找到 journalctl' >&2; exit 1; }\njournalctl --vacuum-time=7d --vacuum-size=200M"
		}
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不支持的系统操作: %s", action))
		return
	}

	out, runErr := client.RunSudo(cmd)
	if runErr != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = runErr.Error()
		}
		writeErr(w, http.StatusBadRequest, fmt.Errorf("执行 %s 失败: %s", action, msg))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"action": action,
		"output": strings.TrimSpace(out),
	})
}

// NormalizeAuthorizedKey validates an OpenSSH public key line and returns its canonical line + SHA256 fingerprint.
func NormalizeAuthorizedKey(raw string) (line string, fingerprint string, keyIdentity string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", errors.New("公钥内容不能为空")
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return "", "", "", fmt.Errorf("无效的 SSH 公钥格式: %w", err)
	}
	canon := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	keyIdentity = canon // "<type> <base64>" without comment
	if c := strings.TrimSpace(comment); c != "" {
		canon = canon + " " + c
	}
	return canon, ssh.FingerprintSHA256(pub), keyIdentity, nil
}

// DeriveAuthorizedKeyFromPrivateKey extracts the OpenSSH public key line from a PEM private key.
func DeriveAuthorizedKeyFromPrivateKey(pemText, passphrase, comment string) (line string, fingerprint string, err error) {
	pemText = strings.TrimSpace(pemText)
	if pemText == "" {
		return "", "", errors.New("托管私钥内容为空")
	}
	signer, err := ssh.ParsePrivateKey([]byte(pemText))
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			if passphrase == "" {
				return "", "", errors.New("该托管私钥已加密但缺少口令")
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(pemText), []byte(passphrase))
			if err != nil {
				return "", "", fmt.Errorf("解密托管私钥失败: %w", err)
			}
		} else {
			return "", "", fmt.Errorf("解析托管私钥失败: %w", err)
		}
	}
	pub := signer.PublicKey()
	canon := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if c := strings.TrimSpace(comment); c != "" {
		c = strings.ReplaceAll(c, "\n", " ")
		c = strings.ReplaceAll(c, "\r", "")
		canon = canon + " " + c
	}
	return canon, ssh.FingerprintSHA256(pub), nil
}

// MergeAuthorizedKeys merges pubKeyLine into an existing authorized_keys file content with key-level deduplication.
// Duplicate detection compares key type + base64 blob (ignoring comments or options differences on the same key).
func MergeAuthorizedKeys(existing, pubKeyLine string) (merged string, added bool, fingerprint string, err error) {
	canon, fp, targetID, err := NormalizeAuthorizedKey(pubKeyLine)
	if err != nil {
		return "", false, "", err
	}

	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if pub, _, _, _, pErr := ssh.ParseAuthorizedKey([]byte(t)); pErr == nil {
			if strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) == targetID {
				return existing, false, fp, nil
			}
		}
	}

	var b strings.Builder
	trimmedExisting := strings.TrimRight(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	if trimmedExisting != "" {
		b.WriteString(trimmedExisting)
		b.WriteByte('\n')
	}
	b.WriteString(canon)
	b.WriteByte('\n')
	return b.String(), true, fp, nil
}

// POST /api/hosts/{id}/ssh/push-key
func (s *Server) handleHostPushSSHKey(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		SSHKeyID  string `json:"ssh_key_id"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}

	var pubLine string
	if id := strings.TrimSpace(body.SSHKeyID); id != "" {
		key, err := s.Store.GetSSHKey(id)
		if err != nil {
			writeErr(w, http.StatusNotFound, errors.New("未找到指定的托管 SSH 密钥"))
			return
		}
		line, _, err := DeriveAuthorizedKeyFromPrivateKey(key.PrivateKey, key.Passphrase, "dashbord-"+key.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		pubLine = line
	} else {
		pubLine = strings.TrimSpace(body.PublicKey)
	}
	if pubLine == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择一个托管 SSH 密钥或填写公钥内容"))
		return
	}

	host, err := s.Store.GetHost(hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("未找到目标机器"))
		return
	}
	// 每次操作独占会话通道，归还租约时保留其他请求共用的传输连接。
	client, release, err := s.ensureSFTPPool().AcquireSSH(r.Context(), host.Connection(), 12*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	// Read current ~/.ssh/authorized_keys with fail-closed semantics: only treat a confirmed missing
	// file as empty so transient/permission errors can never wipe or corrupt existing authorized keys.
	const missingMarker = "__DASHBORD_AK_MISSING__"
	readScript := `set -e
AK="$HOME/.ssh/authorized_keys"
if [ ! -e "$AK" ]; then
  printf '%s\n' '` + missingMarker + `'
  exit 0
fi
if [ ! -f "$AK" ] || [ ! -r "$AK" ]; then
  echo "目标机 $AK 不可读" >&2
  exit 1
fi
cat "$AK"
`
	existingRaw, readErr := client.RunPOSIXScript(readScript)
	if readErr != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("读取目标机 authorized_keys 失败，已中止写入以防覆盖原有密钥: %s", strings.TrimSpace(existingRaw)))
		return
	}
	existing := existingRaw
	if strings.TrimSpace(existingRaw) == missingMarker {
		existing = ""
	}

	merged, added, fp, err := MergeAuthorizedKeys(existing, pubLine)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	if !added {
		// Still ensure safe permissions on ~/.ssh and authorized_keys.
		_, _ = client.Run(`mkdir -p "$HOME/.ssh" && chmod 700 "$HOME/.ssh" && [ -f "$HOME/.ssh/authorized_keys" ] && chmod 600 "$HOME/.ssh/authorized_keys"`)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"added":           false,
			"already_present": true,
			"fingerprint":     fp,
			"message":         "该公钥已存在于目标机 authorized_keys 中，无需重复写入（已校验目录与文件权限 0700/0600）",
		})
		return
	}

	b64 := base64.StdEncoding.EncodeToString([]byte(merged))
	writeScript := fmt.Sprintf(`set -e
umask 077
mkdir -p "$HOME/.ssh"
chmod 700 "$HOME/.ssh"
TMP=$(mktemp "$HOME/.ssh/authorized_keys.dashbord-XXXXXX")
trap 'rm -f "$TMP"' EXIT
chmod 600 "$TMP"
printf '%%s' %s | { base64 -d 2>/dev/null || base64 -D; } > "$TMP"
mv -f "$TMP" "$HOME/.ssh/authorized_keys"
chmod 600 "$HOME/.ssh/authorized_keys"
trap - EXIT
`, sshkit.ShellQuote(b64))
	if out, err := client.RunPOSIXScript(writeScript); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("写入 authorized_keys 失败: %w (%s)", err, strings.TrimSpace(out)))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"added":           true,
		"already_present": false,
		"fingerprint":     fp,
		"message":         "已成功推送公钥至 ~/.ssh/authorized_keys 并确保 0700/0600 权限",
	})
}
