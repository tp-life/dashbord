package localsvc

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
)

// How a configuration file was detected. "default" is the program's built-in path, only reported when
// the process names no configuration explicitly, so it is the file actually read.
const (
	ViaOpen    = "open"
	ViaArgs    = "args"
	ViaEnv     = "env"
	ViaEnvFile = "env-file"
	ViaMount   = "mount"
	ViaDefault = "default"
)

var viaRank = map[string]int{ViaOpen: 0, ViaArgs: 1, ViaEnvFile: 2, ViaMount: 3, ViaEnv: 4, ViaDefault: 5}

// detectedConfig is a configuration file the service is (likely) using.
type detectedConfig struct {
	Path   string
	Via    string
	Reason string
	// Unverified: the path sits behind a directory we may not read (e.g. /root/...), so its existence
	// still has to be confirmed through sudo.
	Unverified bool
}

func (d detectedConfig) explicit() bool { return d.Via != ViaDefault }

// launchSpec is how a service is declared to start, used when the process isn't running
// (and to resolve relative paths against its working directory).
type launchSpec struct {
	Argv     []string
	Cwd      string
	EnvFiles []string
	Env      map[string]string
}

// launchSpecer is implemented by providers that know the declared start command.
type launchSpecer interface {
	LaunchSpec(ctx context.Context, svc *store.LocalService) *launchSpec
}

// configDetector is implemented by providers with their own detection (docker bind mounts).
type configDetector interface {
	DetectConfig(ctx context.Context, svc *store.LocalService) []detectedConfig
}

const (
	maxSniffProcs  = 16
	maxOpenProcs   = 6
	maxDetected    = 24
	sniffCacheTTL  = 20 * time.Second
	sniffTimeLimit = 4 * time.Second
)

type sniffCache struct {
	mu      sync.Mutex
	entries map[string]sniffEntry
}

type sniffEntry struct {
	at    time.Time
	files []detectedConfig
}

// detectConfigs finds configuration files the service uses. With fresh=false a result younger than
// sniffCacheTTL is reused (reads / writes only need the allow-list, not a rescan).
func (m *Module) detectConfigs(ctx context.Context, p Provider, svc *store.LocalService, fresh bool) []detectedConfig {
	if !fresh {
		m.sniff.mu.Lock()
		e, ok := m.sniff.entries[svc.ID]
		m.sniff.mu.Unlock()
		if ok && time.Since(e.at) < sniffCacheTTL {
			return e.files
		}
	}
	ctx, cancel := context.WithTimeout(ctx, sniffTimeLimit)
	defer cancel()

	var out []detectedConfig
	if d, ok := p.(configDetector); ok {
		out = append(out, d.DetectConfig(ctx, svc)...)
	}
	var spec *launchSpec
	if ls, ok := p.(launchSpecer); ok {
		spec = ls.LaunchSpec(ctx, svc)
	}
	sawProcess := false
	var procProgs []string
	// Processes inside containers see a different filesystem: their argv paths mean nothing on the host.
	if p.Kind() != store.LocalKindDocker {
		if st, err := p.Status(ctx, svc); err == nil && st != nil {
			roots := st.PIDs
			if len(roots) == 0 && st.MainPID > 0 {
				roots = []int{st.MainPID}
			}
			pids := m.col.table(ctx).expand(roots)
			if len(pids) > maxSniffProcs {
				pids = pids[:maxSniffProcs]
			}
			for i, pid := range pids {
				found, prog, ok := m.sniffProc(ctx, pid, i < maxOpenProcs, spec)
				if ok {
					sawProcess = true
				}
				if prog != "" {
					procProgs = append(procProgs, prog)
				}
				out = append(out, found...)
			}
		}
	}
	if spec != nil {
		for _, f := range spec.EnvFiles {
			switch statPath(f) {
			case fileRegular:
				out = append(out, detectedConfig{Path: f, Via: ViaEnvFile, Reason: "EnvironmentFile"})
			case fileDenied:
				out = append(out, detectedConfig{Path: f, Via: ViaEnvFile, Reason: "EnvironmentFile", Unverified: true})
			}
		}
		if !sawProcess || !hasExplicit(out) {
			// Not running, or the running process's argv/env/files could not be inspected (e.g. a
			// root daemon on macOS): fall back to what the declared command line points at.
			out = append(out, sniffArgv(spec.Argv, spec.Cwd, 0)...)
			out = append(out, sniffEnv(spec.Env, spec.Cwd)...)
			if len(spec.Argv) > 0 {
				procProgs = append(procProgs, commandName(spec.Argv))
			}
		}
	}
	if !hasExplicit(out) {
		for _, prog := range uniqueStrings(procProgs) {
			out = append(out, defaultConfigs(prog)...)
		}
	}
	out = mergeDetected(m.verifyPrivileged(ctx, out))

	m.sniff.mu.Lock()
	if m.sniff.entries == nil {
		m.sniff.entries = map[string]sniffEntry{}
	}
	m.sniff.entries[svc.ID] = sniffEntry{at: time.Now(), files: out}
	m.sniff.mu.Unlock()
	return out
}

// verifyPrivileged confirms paths we may not stat ourselves (e.g. /root/.config/x.yaml) with
// `sudo test -f`. Without sudo they are kept: the service named them explicitly.
func (m *Module) verifyPrivileged(ctx context.Context, in []detectedConfig) []detectedConfig {
	out := in[:0]
	checked := map[string]bool{}
	for _, d := range in {
		if d.Unverified {
			ok, seen := checked[d.Path]
			if !seen {
				_, err := m.r.Run(ctx, Cmd{Name: "test", Args: []string{"-f", d.Path}, Sudo: true})
				ok = err == nil || errors.Is(err, ErrSudoRequired) || ctx.Err() != nil
				checked[d.Path] = ok
			}
			if !ok {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}

func (m *Module) forgetSniff(id string) {
	m.sniff.mu.Lock()
	delete(m.sniff.entries, id)
	m.sniff.mu.Unlock()
}

type procSnap struct {
	argv   []string
	argErr error
	cwd    string
	name   string
	env    []string
	open   []string
}

func (m *Module) readProcSnap(ctx context.Context, pid int32, withOpen bool) (procSnap, bool) {
	if m.procReader != nil {
		return m.procReader(ctx, pid, withOpen)
	}
	cp := m.col.proc(ctx, pid)
	if cp == nil {
		return procSnap{}, false
	}
	var s procSnap
	cp.mu.Lock()
	s.argv, s.argErr = cp.p.CmdlineSliceWithContext(ctx)
	s.cwd, _ = cp.p.CwdWithContext(ctx)
	s.name, _ = cp.p.NameWithContext(ctx)
	s.env, _ = cp.p.EnvironWithContext(ctx)
	if withOpen {
		if files, err := cp.p.OpenFilesWithContext(ctx); err == nil {
			for _, f := range files {
				s.open = append(s.open, f.Path)
			}
		}
	}
	cp.mu.Unlock()
	if withOpen && s.open == nil && runtime.GOOS == "darwin" {
		s.open = m.lsofFiles(ctx, pid)
	}
	return s, true
}

// sniffProc inspects one running process: argv, environment and open files. ok=false when none of
// argv, environment or open files could be read (e.g. a root process on macOS inspected by a
// non-root user); prog still carries the process name for default-config fallback.
func (m *Module) sniffProc(ctx context.Context, pid int32, withOpen bool, spec *launchSpec) ([]detectedConfig, string, bool) {
	s, ok := m.readProcSnap(ctx, pid, withOpen)
	if !ok {
		return nil, "", false
	}
	if s.cwd == "" && spec != nil {
		s.cwd = spec.Cwd // root-owned processes hide their cwd; the unit's WorkingDirectory is the same
	}
	prog := s.name
	if len(s.argv) > 0 {
		prog = commandName(s.argv)
	}
	// On macOS (or hidepid Linux), Name() still succeeds via kinfo_proc even when argv, env and open
	// files are all denied. Only treat the process as inspected when at least one of those succeeded.
	if (s.argErr != nil || len(s.argv) == 0) && len(s.env) == 0 && len(s.open) == 0 {
		return nil, prog, false
	}

	var out []detectedConfig
	for _, f := range s.open {
		if isConfigCandidate(f) && isRegularFile(f) {
			out = append(out, detectedConfig{Path: f, Via: ViaOpen, Reason: "进程 " + itoa(int(pid)) + " 正打开该文件"})
		}
	}
	out = append(out, sniffArgv(s.argv, s.cwd, 0)...)
	envMap := map[string]string{}
	for _, kv := range s.env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	out = append(out, sniffEnv(envMap, s.cwd)...)
	return out, prog, true
}

// lsofFiles lists regular files a process has open (macOS has no /proc).
func (m *Module) lsofFiles(ctx context.Context, pid int32) []string {
	b, err := m.r.Run(ctx, Cmd{Name: "lsof", Args: []string{"-nP", "-a", "-p", itoa(int(pid)), "-d", "^txt,^mem", "-Fn"}})
	if err != nil && len(b) == 0 {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "n/") {
			out = append(out, line[1:])
		}
	}
	return out
}

// configFlags take a configuration file as their value. strictFlags are ambiguous (e.g. `tail -f`)
// so their value must also look like a configuration file name.
var configFlags = map[string]bool{
	"-c": true, "--config": true, "-config": true, "--conf": true, "-conf": true,
	"--config-file": true, "--configfile": true, "-configfile": true, "--config-path": true,
	"--cfg": true, "-C": true, "--env-file": true, "--envfile": true,
	"--defaults-file": true, "--defaults-extra-file": true, "-y": true, "--fpm-config": true,
	"--settings": true, "--rcfile": true, "-ini": true, "--ini": true, "-f": true, "--file": true,
}

var strictFlags = map[string]bool{"-f": true, "--file": true, "-C": true, "-y": true}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true}

// sniffArgv finds configuration files referenced on a command line.
func sniffArgv(argv []string, cwd string, depth int) []detectedConfig {
	if len(argv) == 0 || depth > 2 {
		return nil
	}
	var out []detectedConfig
	// explicit: the value of a configuration flag, so the path is trusted even if we cannot stat it.
	add := func(val, reason string, strict, explicit bool) {
		path := resolvePath(val, cwd)
		if path == "" || (strict && !looksLikeConfigName(path) && !strings.HasPrefix(path, "/etc/")) {
			return
		}
		switch statPath(path) {
		case fileRegular:
			out = append(out, detectedConfig{Path: path, Via: ViaArgs, Reason: reason})
		case fileDenied:
			// Root-only location named explicitly on the command line: keep it, confirm through sudo later.
			if explicit || looksLikeConfigName(path) {
				out = append(out, detectedConfig{Path: path, Via: ViaArgs, Reason: reason, Unverified: true})
			}
		}
	}
	// Leading VAR=value assignments of a shell command, then the program itself.
	start := 0
	for start < len(argv)-1 {
		k, v, ok := strings.Cut(argv[start], "=")
		if !ok || !isEnvName(k) {
			break
		}
		if looksLikeConfigName(v) {
			add(v, "环境变量 "+k, false, false)
		}
		start++
	}
	prog := filepath.Base(argv[start])
	for i := start + 1; i < len(argv); i++ {
		a := argv[i]
		if shells[prog] && a == "-c" && i+1 < len(argv) {
			out = append(out, sniffArgv(splitWords(argv[i+1]), cwd, depth+1)...)
			i++
			continue
		}
		if a == "&&" || a == "||" || a == ";" || a == "|" || a == "&" {
			// Next command of a shell line: sniff it as its own argv.
			out = append(out, sniffArgv(argv[i+1:], cwd, depth+1)...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flag, val, hasEq := strings.Cut(a, "=")
			if configFlags[flag] {
				if !hasEq && i+1 < len(argv) {
					val = argv[i+1]
					i++
				}
				add(val, "启动参数 "+flag, strictFlags[flag], true)
				continue
			}
			if (prog == "postgres" || prog == "postmaster") && flag == "-D" {
				dir := val
				if !hasEq && i+1 < len(argv) {
					dir = argv[i+1]
					i++
				}
				for _, f := range []string{"postgresql.conf", "postgresql.auto.conf", "pg_hba.conf", "pg_ident.conf"} {
					add(filepath.Join(dir, f), "数据目录 -D", false, false)
				}
				continue
			}
			if hasEq && looksLikeConfigName(val) {
				add(val, "启动参数 "+flag, false, false)
			}
			continue
		}
		if k, v, ok := strings.Cut(a, "="); ok && isEnvName(k) {
			// VAR=value prefix of a shell command line, or key=value style options.
			if looksLikeConfigName(v) {
				add(v, "启动参数 "+k, false, false)
			}
			continue
		}
		if looksLikeConfigName(a) {
			add(a, "启动参数", false, false)
		}
	}
	return out
}

func sniffEnv(env map[string]string, cwd string) []detectedConfig {
	var out []detectedConfig
	for k, v := range env {
		if !looksLikeConfigName(v) || strings.HasPrefix(k, "DASHBORD_") {
			continue
		}
		path := resolvePath(v, cwd)
		if path == "" {
			continue
		}
		switch statPath(path) {
		case fileRegular:
			out = append(out, detectedConfig{Path: path, Via: ViaEnv, Reason: "环境变量 " + k})
		case fileDenied:
			out = append(out, detectedConfig{Path: path, Via: ViaEnv, Reason: "环境变量 " + k, Unverified: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// knownDefaults maps a program name to the configuration it reads when no path is given.
var knownDefaults = map[string][]string{
	"nginx":                  {"/etc/nginx/nginx.conf", "/usr/local/etc/nginx/nginx.conf", "/opt/homebrew/etc/nginx/nginx.conf"},
	"sshd":                   {"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d/*.conf", "/private/etc/ssh/sshd_config"},
	"mysqld":                 {"/etc/my.cnf", "/etc/mysql/my.cnf", "/usr/local/etc/my.cnf", "/opt/homebrew/etc/my.cnf"},
	"mariadbd":               {"/etc/my.cnf", "/etc/mysql/my.cnf", "/etc/my.cnf.d/*.cnf", "/opt/homebrew/etc/my.cnf"},
	"redis-server":           {"/etc/redis/redis.conf", "/etc/redis.conf", "/usr/local/etc/redis.conf", "/opt/homebrew/etc/redis.conf"},
	"caddy":                  {"/etc/caddy/Caddyfile"},
	"dockerd":                {"/etc/docker/daemon.json"},
	"containerd":             {"/etc/containerd/config.toml"},
	"haproxy":                {"/etc/haproxy/haproxy.cfg"},
	"dnsmasq":                {"/etc/dnsmasq.conf", "/etc/dnsmasq.d/*.conf"},
	"chronyd":                {"/etc/chrony.conf", "/etc/chrony/chrony.conf"},
	"cupsd":                  {"/etc/cups/cupsd.conf"},
	"avahi-daemon":           {"/etc/avahi/avahi-daemon.conf"},
	"NetworkManager":         {"/etc/NetworkManager/NetworkManager.conf", "/etc/NetworkManager/conf.d/*.conf"},
	"systemd-journald":       {"/etc/systemd/journald.conf", "/etc/systemd/journald.conf.d/*.conf"},
	"systemd-timesyncd":      {"/etc/systemd/timesyncd.conf", "/etc/systemd/timesyncd.conf.d/*.conf"},
	"systemd-resolved":       {"/etc/systemd/resolved.conf", "/etc/systemd/resolved.conf.d/*.conf"},
	"systemd-logind":         {"/etc/systemd/logind.conf", "/etc/systemd/logind.conf.d/*.conf"},
	"systemd-networkd":       {"/etc/systemd/networkd.conf", "/etc/systemd/network/*.network"},
	"bluetoothd":             {"/etc/bluetooth/main.conf"},
	"smbd":                   {"/etc/samba/smb.conf"},
	"named":                  {"/etc/named.conf", "/etc/bind/named.conf"},
	"postfix":                {"/etc/postfix/main.cf"},
	"vsftpd":                 {"/etc/vsftpd.conf", "/etc/vsftpd/vsftpd.conf"},
	"prometheus":             {"/etc/prometheus/prometheus.yml"},
	"grafana-server":         {"/etc/grafana/grafana.ini"},
	"mongod":                 {"/etc/mongod.conf", "/usr/local/etc/mongod.conf", "/opt/homebrew/etc/mongod.conf"},
	"php-fpm":                {"/etc/php-fpm.conf", "/usr/local/etc/php-fpm.conf"},
	"tailscaled":             {"/etc/default/tailscaled"},
	"cron":                   {"/etc/crontab"},
	"crond":                  {"/etc/crontab"},
	"unbound":                {"/etc/unbound/unbound.conf"},
	"squid":                  {"/etc/squid/squid.conf"},
	"rsyslogd":               {"/etc/rsyslog.conf", "/etc/rsyslog.d/*.conf"},
	"wpa_supplicant":         {"/etc/wpa_supplicant/wpa_supplicant.conf"},
	"systemd-udevd":          {"/etc/udev/udev.conf"},
	"pipewire":               {"~/.config/pipewire/pipewire.conf"},
	"systemd-oomd":           {"/etc/systemd/oomd.conf"},
	"systemd-homed":          {"/etc/systemd/homed.conf"},
	"systemd-coredump":       {"/etc/systemd/coredump.conf"},
	"syncthing":              {"~/.config/syncthing/config.xml", "~/.local/state/syncthing/config.xml"},
	"etcd":                   {"/etc/etcd/etcd.conf.yml"},
	"elasticsearch":          {"/etc/elasticsearch/elasticsearch.yml"},
	"kubelet":                {"/var/lib/kubelet/config.yaml"},
	"frpc":                   {"/etc/frp/frpc.toml", "/etc/frp/frpc.ini"},
	"frps":                   {"/etc/frp/frps.toml", "/etc/frp/frps.ini"},
	"clash":                  {"~/.config/clash/config.yaml"},
	"mihomo":                 {"~/.config/mihomo/config.yaml", "/etc/mihomo/config.yaml"},
	"proxyd":                 {"~/.config/proxyd/config.yaml", "/var/root/.config/proxyd/config.yaml", "/root/.config/proxyd/config.yaml"},
	"sing-box":               {"/etc/sing-box/config.json"},
	"xray":                   {"/usr/local/etc/xray/config.json"},
	"v2ray":                  {"/usr/local/etc/v2ray/config.json"},
	"traefik":                {"/etc/traefik/traefik.yml", "/etc/traefik/traefik.toml"},
	"httpd":                  {"/etc/httpd/conf/httpd.conf", "/usr/local/etc/httpd/httpd.conf", "/opt/homebrew/etc/httpd/httpd.conf"},
	"apache2":                {"/etc/apache2/apache2.conf"},
	"memcached":              {"/etc/memcached.conf", "/etc/sysconfig/memcached"},
	"rabbitmq-server":        {"/etc/rabbitmq/rabbitmq.conf"},
	"influxd":                {"/etc/influxdb/config.toml"},
	"loki":                   {"/etc/loki/config.yml"},
	"promtail":               {"/etc/promtail/config.yml"},
	"gitea":                  {"/etc/gitea/app.ini"},
	"minio":                  {"/etc/default/minio"},
	"systemd-journal-remote": {"/etc/systemd/journal-remote.conf"},
}

// defaultConfigs returns the existing default configuration files for a program.
func defaultConfigs(prog string) []detectedConfig {
	prog = strings.TrimSuffix(prog, ":") // "nginx: master process" style names
	patterns := knownDefaults[prog]
	var out []detectedConfig
	for _, pat := range patterns {
		matches, _ := filepath.Glob(expandHome(pat))
		sort.Strings(matches)
		for _, f := range matches {
			if isRegularFile(f) {
				out = append(out, detectedConfig{Path: f, Via: ViaDefault, Reason: prog + " 的默认配置路径"})
			}
		}
	}
	return out
}

// commandName is the program a command line runs, looking through `sh -c "..."`, `env` and sudo wrappers.
func commandName(argv []string) string {
	if tok := programToken(argv); tok != "" {
		return filepath.Base(tok)
	}
	return ""
}

// programToken returns the program word of a command line as written (path or bare name), unwrapping
// `sh -c "..."`, env / sudo / nohup / exec, leading VAR=value assignments and `cd dir &&` prefixes.
func programToken(argv []string) string {
	for depth := 0; depth < 4 && len(argv) > 0; depth++ {
		prog := filepath.Base(argv[0])
		switch {
		case shells[prog] && len(argv) >= 3 && argv[1] == "-c":
			argv = splitWords(argv[2])
			continue
		case prog == "env" || prog == "sudo" || prog == "exec" || prog == "nohup" || prog == "setsid":
			rest := argv[1:]
			for len(rest) > 0 && (strings.HasPrefix(rest[0], "-") || strings.Contains(rest[0], "=")) {
				rest = rest[1:]
			}
			argv = rest
			continue
		case prog == "cd" || prog == "export" || prog == "source" || prog == "." || prog == "set" || prog == "ulimit":
			next := -1
			for i, w := range argv {
				if w == "&&" || w == ";" {
					next = i + 1
					break
				}
			}
			if next < 0 || next >= len(argv) {
				return ""
			}
			argv = argv[next:]
			continue
		}
		for len(argv) > 1 && strings.Contains(argv[0], "=") && isEnvName(strings.SplitN(argv[0], "=", 2)[0]) {
			argv = argv[1:]
		}
		if strings.Contains(argv[0], "=") && isEnvName(strings.SplitN(argv[0], "=", 2)[0]) {
			return ""
		}
		return argv[0]
	}
	return ""
}

var configExts = map[string]bool{
	".conf": true, ".cnf": true, ".cfg": true, ".config": true, ".ini": true, ".yaml": true, ".yml": true,
	".toml": true, ".json": true, ".json5": true, ".jsonc": true, ".env": true, ".properties": true,
	".xml": true, ".hcl": true, ".plist": true, ".network": true, ".netdev": true, ".rules": true,
	".cf": true, ".service": true,
}

var configBaseNames = map[string]bool{
	"Caddyfile": true, ".env": true, "sshd_config": true, "ssh_config": true, "crontab": true,
	"Corefile": true, "nginx.conf": true, "httpd.conf": true, "Procfile": true,
}

func looksLikeConfigName(p string) bool {
	if p == "" || strings.ContainsAny(p, "\n\x00") || len(p) > 1024 {
		return false
	}
	base := filepath.Base(p)
	if configBaseNames[base] || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, "_config") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(base))
	return configExts[ext]
}

// noisyOpenFiles are read by libc and almost every process; they say nothing about the service.
var noisyOpenFiles = map[string]bool{
	"/etc/resolv.conf": true, "/etc/nsswitch.conf": true, "/etc/hosts": true, "/etc/host.conf": true,
	"/etc/gai.conf": true, "/etc/ld.so.conf": true, "/etc/passwd": true, "/etc/group": true,
}

func isConfigCandidate(path string) bool {
	if !filepath.IsAbs(path) || noisyOpenFiles[path] || strings.HasSuffix(path, " (deleted)") {
		return false
	}
	for _, pre := range []string{"/proc/", "/sys/", "/dev/", "/memfd:", "/usr/share/", "/usr/lib/", "/System/", "/Library/Caches/"} {
		if strings.HasPrefix(path, pre) {
			return false
		}
	}
	if strings.Contains(path, "/node_modules/") || strings.Contains(path, "/.cache/") || strings.Contains(path, "/site-packages/") {
		return false
	}
	return looksLikeConfigName(path)
}

func resolvePath(val, cwd string) string {
	val = strings.Trim(strings.TrimSpace(val), `"'`)
	if val == "" || strings.ContainsAny(val, "$`*?\n") {
		return ""
	}
	val = expandHome(val)
	if !filepath.IsAbs(val) {
		if cwd == "" {
			return ""
		}
		val = filepath.Join(expandHome(cwd), val)
	}
	return filepath.Clean(val)
}

type fileState int

const (
	fileMissing fileState = iota
	fileRegular
	fileDenied // exists or not: a parent directory or the file itself is not accessible to us
	fileOther  // directory, socket, too large...
)

func statPath(path string) fileState {
	st, err := os.Stat(path)
	switch {
	case err == nil && st.Mode().IsRegular() && st.Size() <= maxConfigBytes:
		return fileRegular
	case err == nil:
		return fileOther
	case errors.Is(err, os.ErrPermission):
		return fileDenied
	}
	return fileMissing
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Size() <= maxConfigBytes
}

func isEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func hasExplicit(list []detectedConfig) bool {
	for _, d := range list {
		if d.explicit() {
			return true
		}
	}
	return false
}

// mergeDetected dedupes by path keeping the strongest evidence, strongest first.
func mergeDetected(in []detectedConfig) []detectedConfig {
	best := map[string]int{}
	var out []detectedConfig
	for _, d := range in {
		d.Path = filepath.Clean(d.Path)
		if i, ok := best[d.Path]; ok {
			if viaRank[d.Via] < viaRank[out[i].Via] {
				out[i] = d
			}
			continue
		}
		best[d.Path] = len(out)
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return viaRank[out[i].Via] < viaRank[out[j].Via] })
	if len(out) > maxDetected {
		out = out[:maxDetected]
	}
	return out
}

// splitWords splits a shell command line into words (quotes and backslashes; no expansion).
// Operators such as && | ; become their own words so each command can be inspected.
func splitWords(s string) []string {
	var words []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			cur.WriteByte(s[i+1])
			inWord = true
			i++
		case c == '\'' || c == '"':
			j := strings.IndexByte(s[i+1:], c)
			if j < 0 {
				cur.WriteString(s[i+1:])
				i = len(s)
			} else {
				cur.WriteString(s[i+1 : i+1+j])
				i += j + 1
			}
			inWord = true
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		case c == ';' || c == '|' || c == '&':
			flush()
			op := string(c)
			if i+1 < len(s) && (s[i+1] == '|' || s[i+1] == '&') && c != ';' {
				op += string(s[i+1])
				i++
			}
			words = append(words, op)
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	flush()
	return words
}
