package localsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os/user"
	"sort"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/store"
)

// ---- systemd ----

var systemdAboutProps = "Description,Documentation,NRestarts,Result,Type,User,Restart,NeedDaemonReload,TriggeredBy,FragmentPath,Names"

var systemdTypeZh = map[string]string{
	"simple": "simple（前台常驻进程）", "exec": "exec（前台常驻进程）", "forking": "forking（后台守护进程）",
	"oneshot": "oneshot（执行一次即退出）", "notify": "notify（就绪后主动通知 systemd）", "dbus": "dbus（注册 D-Bus 名称后就绪）",
	"idle": "idle（空闲时启动）", "notify-reload": "notify-reload（就绪后通知 systemd，支持热重载）",
}

var restartZh = map[string]string{
	"no": "不自动重启", "on-failure": "异常退出时重启", "always": "总是重启", "on-abnormal": "被信号杀死或超时时重启",
	"on-abort": "被信号杀死时重启", "on-success": "正常退出时重启", "on-watchdog": "看门狗超时时重启",
	"unless-stopped": "除非手动停止，否则总是重启",
}

func (p *systemdProvider) About(ctx context.Context, svc *store.LocalService, st *Status) *providerAbout {
	b, err := p.r.Run(ctx, Cmd{Name: "systemctl", Args: scopeArgs(svc.Scope, "show", svc.Ref, "-p", systemdAboutProps, "--no-pager")})
	if err != nil {
		return nil
	}
	return systemdAbout(parseKeyValues(b), svc.Scope)
}

func systemdAbout(kv map[string]string, scope string) *providerAbout {
	pa := &providerAbout{}
	if d := kv["Description"]; d != "" && !strings.HasSuffix(d, ".service") {
		pa.Summary = d
	}
	for _, d := range splitWords(kv["Documentation"]) { // values are quoted: "man:sshd(8)" "https://..."
		pa.Docs = append(pa.Docs, d)
		if pa.Homepage == "" && strings.HasPrefix(d, "http") {
			pa.Homepage = d
		}
	}
	if f := kv["FragmentPath"]; f != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "Unit 文件", Value: f, Mono: true})
	}
	if t := kv["Type"]; t != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "启动类型", Value: firstNonEmpty(systemdTypeZh[t], t)})
	}
	runAs := kv["User"]
	if runAs == "" {
		if scope == "user" {
			if u, err := user.Current(); err == nil {
				runAs = u.Username
			}
		} else {
			runAs = "root"
		}
	}
	pa.Facts = append(pa.Facts, AboutFact{Label: "运行用户", Value: runAs, Mono: true})
	if r := kv["Restart"]; r != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "重启策略", Value: firstNonEmpty(restartZh[r], r)})
	}
	if t := kv["TriggeredBy"]; t != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "触发方式", Value: "按需启动，由 " + t + " 触发", Mono: false})
	}
	if names := strings.Fields(kv["Names"]); len(names) > 1 {
		pa.Facts = append(pa.Facts, AboutFact{Label: "别名", Value: strings.Join(names[1:], " "), Mono: true})
	}
	if kv["NeedDaemonReload"] == "yes" {
		pa.Health = append(pa.Health, HealthItem{Level: "warn", Text: "unit 文件已在磁盘上修改，但 systemd 还未重新加载（需要 daemon-reload 后重启服务）"})
	}
	if n, _ := strconv.Atoi(kv["NRestarts"]); n > 0 {
		pa.Health = append(pa.Health, HealthItem{Level: "warn", Text: fmt.Sprintf("systemd 已自动重启该服务 %d 次，进程可能在反复崩溃", n)})
	}
	if r := kv["Result"]; r != "" && r != "success" {
		pa.Health = append(pa.Health, HealthItem{Level: "warn", Text: "上一次运行结果：" + systemdResultZh(r)})
	}
	return pa
}

func systemdResultZh(r string) string {
	m := map[string]string{
		"exit-code": "进程以非 0 退出码退出", "signal": "进程被信号杀死", "core-dump": "进程崩溃并产生了 core dump",
		"timeout": "启动或停止超时", "watchdog": "看门狗超时", "start-limit-hit": "短时间内重启次数过多，已被 systemd 停止重试",
		"resources": "资源不足（如无法创建进程或打开文件）", "oom-kill": "内存不足被 OOM Killer 结束", "protocol": "服务未按约定通知就绪",
	}
	if zh, ok := m[r]; ok {
		return zh + "（" + r + "）"
	}
	return r
}

// RecentIssues reads warning-and-above journal entries of the unit.
func (p *systemdProvider) RecentIssues(ctx context.Context, svc *store.LocalService, n int) ([]LogIssue, string) {
	args := scopeArgs(svc.Scope, "-u", svc.Ref, "-p", "warning", "-n", itoa(n), "--no-pager", "-q",
		"-o", "json", "--output-fields=PRIORITY,MESSAGE")
	sudo, err := p.journalSudo(ctx, svc)
	if err != nil {
		return []LogIssue{}, ""
	}
	b, err := p.r.Run(ctx, Cmd{Name: "journalctl", Args: args, Sudo: sudo})
	if err != nil && len(b) == 0 {
		return []LogIssue{}, ""
	}
	return parseJournalIssues(b), "journald 中 warning 及以上级别的日志"
}

func parseJournalIssues(b []byte) []LogIssue {
	out := []LogIssue{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var e struct {
			Priority string          `json:"PRIORITY"`
			Message  json.RawMessage `json:"MESSAGE"`
			TS       string          `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		var msg string
		if json.Unmarshal(e.Message, &msg) != nil {
			var raw []byte // binary-safe messages are encoded as byte arrays
			if json.Unmarshal(e.Message, &raw) != nil {
				continue
			}
			msg = string(raw)
		}
		level := "warn"
		if pr, err := strconv.Atoi(e.Priority); err == nil && pr <= 3 {
			level = "error"
		}
		ts := ""
		if us, err := strconv.ParseInt(e.TS, 10, 64); err == nil {
			ts = time.UnixMicro(us).Format("01-02 15:04:05")
		}
		if r := []rune(msg); len(r) > 400 {
			msg = string(r[:400]) + "…"
		}
		out = append(out, LogIssue{Level: level, Time: ts, Text: strings.TrimSpace(msg)})
	}
	return out
}

// ---- docker ----

func (p *dockerProvider) About(ctx context.Context, svc *store.LocalService, st *Status) *providerAbout {
	doc, err := p.Inspect(ctx, svc)
	if err != nil {
		return nil
	}
	d, _ := doc.(map[string]any)
	return dockerAbout(d)
}

func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, k := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func digString(m map[string]any, path ...string) string {
	s, _ := dig(m, path...).(string)
	return s
}

func dockerAbout(d map[string]any) *providerAbout {
	pa := &providerAbout{}
	if d == nil {
		return pa
	}
	labels := map[string]string{}
	if lm, ok := dig(d, "Config", "Labels").(map[string]any); ok {
		for k, v := range lm {
			if s, ok := v.(string); ok {
				labels[k] = s
			}
		}
	}
	image := digString(d, "Config", "Image")
	imgBase := image
	if i := strings.LastIndex(imgBase, "/"); i >= 0 {
		imgBase = imgBase[i+1:]
	}
	imgBase, _, _ = strings.Cut(imgBase, ":")
	imgBase, _, _ = strings.Cut(imgBase, "@")
	pa.Summary = firstNonEmpty(knownServiceSummary(imgBase), labels["org.opencontainers.image.description"], labels["org.opencontainers.image.title"])
	pa.Homepage = firstNonEmpty(labels["org.opencontainers.image.url"], labels["org.opencontainers.image.source"])
	if src := labels["org.opencontainers.image.source"]; src != "" && src != pa.Homepage {
		pa.Docs = append(pa.Docs, src)
	}
	if doc := labels["org.opencontainers.image.documentation"]; doc != "" {
		pa.Docs = append(pa.Docs, doc)
	}

	pa.Facts = append(pa.Facts, AboutFact{Label: "镜像", Value: image, Mono: true})
	if v := labels["org.opencontainers.image.version"]; v != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "镜像版本", Value: v, Mono: true})
	}
	if proj := labels["com.docker.compose.project"]; proj != "" {
		v := proj
		if s := labels["com.docker.compose.service"]; s != "" {
			v += " / " + s
		}
		pa.Facts = append(pa.Facts, AboutFact{Label: "Compose 项目", Value: v, Mono: true})
	}
	if ports := dockerPortSummary(dig(d, "NetworkSettings", "Ports")); ports != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "端口映射", Value: ports, Mono: true})
	}
	if rp := digString(d, "HostConfig", "RestartPolicy", "Name"); rp != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "重启策略", Value: firstNonEmpty(restartZh[rp], rp)})
	}
	if c := digString(d, "Created"); c != "" {
		if t, err := time.Parse(time.RFC3339Nano, c); err == nil {
			pa.Facts = append(pa.Facts, AboutFact{Label: "容器创建于", Value: t.Local().Format("2006-01-02 15:04")})
		}
	}

	if n, ok := dig(d, "RestartCount").(float64); ok && n > 0 {
		pa.Health = append(pa.Health, HealthItem{Level: "warn", Text: fmt.Sprintf("容器已被自动重启 %d 次，可能在反复崩溃", int(n))})
	}
	if oom, _ := dig(d, "State", "OOMKilled").(bool); oom {
		pa.Health = append(pa.Health, HealthItem{Level: "error", Text: "容器曾因内存不足被结束（OOMKilled），考虑调大内存限制"})
	}
	switch digString(d, "State", "Health", "Status") {
	case "unhealthy":
		pa.Health = append(pa.Health, HealthItem{Level: "error", Text: "容器健康检查失败（unhealthy）"})
	case "starting":
		pa.Health = append(pa.Health, HealthItem{Level: "info", Text: "容器健康检查进行中（starting）"})
	case "healthy":
		pa.Health = append(pa.Health, HealthItem{Level: "info", Text: "容器健康检查通过（healthy）"})
	}
	return pa
}

func dockerPortSummary(v any) string {
	pm, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	var parts []string
	for cport, binds := range pm {
		list, _ := binds.([]any)
		if len(list) == 0 {
			continue
		}
		seen := map[string]bool{}
		for _, b := range list {
			bm, _ := b.(map[string]any)
			hp, _ := bm["HostPort"].(string)
			if hp == "" || seen[hp] {
				continue
			}
			seen[hp] = true
			parts = append(parts, ":"+hp+" → "+cport)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "  ")
}

// ---- brew ----

func (p *brewProvider) About(ctx context.Context, svc *store.LocalService, st *Status) *providerAbout {
	pi := brewInfo(ctx, p.r, svc.Ref)
	if pi == nil {
		return nil
	}
	pa := &providerAbout{Summary: pi.Description, Homepage: pi.URL, Package: pi}
	if prefix := p.brewPrefix(ctx); prefix != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "Homebrew 前缀", Value: prefix, Mono: true})
	}
	return pa
}

// ---- launchd ----

func (p *launchdProvider) About(ctx context.Context, svc *store.LocalService, st *Status) *providerAbout {
	pa := &providerAbout{}
	plist := p.plistPath(ctx, svc)
	if plist != "" {
		pa.Facts = append(pa.Facts, AboutFact{Label: "plist", Value: plist, Mono: true})
		info := p.readPlist(ctx, plist)
		argv := info.ProgramArguments
		if len(argv) == 0 && info.Program != "" {
			argv = []string{info.Program}
		}
		pa.Binary = resolveProgram(programToken(argv))
	}
	pa.Facts = append(pa.Facts, AboutFact{Label: "launchd 目标", Value: p.target(svc), Mono: true})
	if kv, err := p.print(ctx, svc); err == nil {
		if runs := kv["runs"]; runs != "" {
			// Periodic jobs legitimately run many times, so this is a fact, not a health finding.
			pa.Facts = append(pa.Facts, AboutFact{Label: "启动次数", Value: runs, Mono: true})
		}
	}
	return pa
}
