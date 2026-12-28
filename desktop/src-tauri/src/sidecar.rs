//! Backend lifecycle (docs/plans/desktop-app.md §4): attach to a running Dashbord for the same data
//! directory if there is one, otherwise start the bundled Go binary and own it.
//!
//! The Go side guarantees a single writer per data directory with a flock (exit code 75 when it is
//! taken), so every race here — a systemd service starting while we spawn, say — ends with one
//! writer and the desktop attached to it.

use std::fs::{self, File, OpenOptions};
use std::net::{SocketAddr, TcpListener, ToSocketAddrs};
use std::path::{Component, Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use serde::Deserialize;
use sha2::{Digest, Sha256};

use crate::config;

/// Exit codes of the Go backend (internal/datadir).
const EXIT_LOCKED: i32 = 75;
const EXIT_SCHEMA_TOO_NEW: i32 = 76;

const DEFAULT_ADDR: &str = "127.0.0.1:9527";
const DEFAULT_CONSOLE_PORT: u16 = 9528;
const READY_TIMEOUT: Duration = Duration::from_secs(10);
const STOP_TIMEOUT: Duration = Duration::from_secs(5);
const LOG_MAX_BYTES: u64 = 5 << 20;
const LOG_KEEP: usize = 3;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Mode {
    /// The desktop started the backend and stops it on quit.
    Managed,
    /// Another process (systemd / launchd / a terminal) runs the backend; the desktop leaves it alone.
    Attached,
}

pub struct Backend {
    pub mode: Mode,
    /// host:port to connect to (loopback).
    pub addr: String,
    /// proxyd console proxy host:port, when enabled.
    pub console_addr: Option<String>,
    pub version: Option<String>,
    /// Loopback-only bearer token for /api/events/stream, handed to a managed backend through
    /// --events-token-fd (None when attached: the page mints one after sign-in if needed).
    pub events_token: Option<String>,
    child: Option<Child>,
}

impl Backend {
    /// 检查当前实例拥有的子进程。仅借用可变 self，返回是否已退出；查询错误或外部服务一律返回否。
    pub fn exited(&mut self) -> bool {
        self.child
            .as_mut()
            .is_some_and(|child| matches!(child.try_wait(), Ok(Some(_))))
    }

    pub fn panel_url(&self) -> String {
        format!("http://{}/", self.addr)
    }

    /// Stops a managed backend: SIGTERM, up to 5 s for the graceful shutdown, then SIGKILL.
    /// An attached backend is never touched.
    pub fn stop(&mut self) {
        let Some(mut child) = self.child.take() else {
            return;
        };
        if matches!(child.try_wait(), Ok(Some(_))) {
            return;
        }
        #[cfg(unix)]
        {
            use nix::sys::signal::{kill, Signal};
            use nix::unistd::Pid;
            let _ = kill(Pid::from_raw(child.id() as i32), Signal::SIGTERM);
            let deadline = Instant::now() + STOP_TIMEOUT;
            while Instant::now() < deadline {
                if matches!(child.try_wait(), Ok(Some(_))) {
                    return;
                }
                std::thread::sleep(Duration::from_millis(50));
            }
        }
        let _ = child.kill();
        let _ = child.wait();
    }
}

#[derive(Debug)]
pub enum StartError {
    /// The bundled backend binary is missing.
    NoBinary(PathBuf),
    /// The database was migrated by a newer Dashbord.
    SchemaTooNew,
    /// The backend exited during startup.
    Exited(Option<i32>),
    /// The backend did not answer /api/health in time.
    Timeout,
    Io(std::io::Error),
}

impl std::fmt::Display for StartError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            StartError::NoBinary(p) => write!(f, "找不到内置后端程序：{}", p.display()),
            StartError::SchemaTooNew => write!(
                f,
                "数据库已被更新版本的 Dashbord 迁移，当前桌面端内置的后端版本过旧，请升级桌面端"
            ),
            StartError::Exited(Some(c)) => write!(f, "后端启动失败（退出码 {c}）"),
            StartError::Exited(None) => write!(f, "后端启动失败（被信号终止）"),
            StartError::Timeout => write!(f, "后端在 {} 秒内未就绪", READY_TIMEOUT.as_secs()),
            StartError::Io(e) => write!(f, "启动后端失败：{e}"),
        }
    }
}

/// /api/health as published by internal/core (see handleHealth).
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(default)]
pub struct Health {
    pub ok: bool,
    pub app: String,
    pub version: Option<String>,
    pub schema_version: Option<i64>,
    pub data_dir_id: Option<String>,
    pub data_dir: Option<String>,
    pub console_addr: Option<String>,
}

enum Probe {
    /// Nothing listens there.
    Free,
    /// A Dashbord for our data directory.
    Ours(Health),
    /// Something else (another program, or a Dashbord for another data directory).
    Foreign,
}

/// Holder record of the Go data directory lock (internal/datadir.Holder).
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
struct Holder {
    pid: i64,
    addr: String,
}

pub fn log_path() -> PathBuf {
    config::data_dir().join("logs").join("desktop-sidecar.log")
}

/// Finds or starts the backend. Blocks for at most ~10 s. `master_key` is the key ring copy of the
/// master key (key ring mode); it reaches the backend through a pipe, never argv or the environment.
pub fn start(master_key: Option<&[u8]>) -> Result<Backend, StartError> {
    let dir = config::data_dir();
    let cfg = config::load();

    // 1. Whoever holds the data directory lock (a service on a non-default port, say).
    if let Some(b) = attach_to_holder(&dir) {
        return Ok(b);
    }

    // 2. The preferred address: the environment, else the port this desktop used last time.
    let env_addr = std::env::var("DASHBORD_ADDR")
        .ok()
        .filter(|v| !v.trim().is_empty());
    let preferred = env_addr
        .clone()
        .or(cfg.managed_addr.clone())
        .unwrap_or_else(|| DEFAULT_ADDR.into());
    let addr = match probe(&connect_addr(&preferred), &dir) {
        Probe::Ours(h) => return Ok(attached(&preferred, h)),
        Probe::Free => preferred,
        Probe::Foreign => {
            let a = free_addr()?;
            eprintln!("[desktop] {preferred} 已被其他程序占用，改用 {a}");
            a
        }
    };
    let console = std::env::var("DASHBORD_PROXYD_CONSOLE_ADDR")
        .ok()
        .filter(|v| !v.trim().is_empty())
        .unwrap_or_else(|| pick_console_addr(cfg.managed_console_addr.as_deref()));

    // 3. Start the bundled backend.
    let events_token = random_token();
    let mut child = spawn(&dir, &addr, &console, master_key, &events_token)?;
    let deadline = Instant::now() + READY_TIMEOUT;
    loop {
        if let Ok(Some(status)) = child.try_wait() {
            return match status.code() {
                // Someone took the lock between our probe and the spawn: attach to them.
                Some(EXIT_LOCKED) => {
                    attach_to_holder(&dir).ok_or(StartError::Exited(Some(EXIT_LOCKED)))
                }
                Some(EXIT_SCHEMA_TOO_NEW) => Err(StartError::SchemaTooNew),
                code => Err(StartError::Exited(code)),
            };
        }
        if let Probe::Ours(h) = probe(&connect_addr(&addr), &dir) {
            if env_addr.is_none() {
                let (a, c) = (addr.clone(), (console != "off").then(|| console.clone()));
                config::update(|cfg| {
                    cfg.managed_addr = Some(a);
                    cfg.managed_console_addr = c;
                });
            }
            return Ok(Backend {
                mode: Mode::Managed,
                addr: connect_addr(&addr),
                console_addr: h.console_addr.as_deref().map(connect_addr),
                version: h.version,
                events_token: Some(events_token),
                child: Some(child),
            });
        }
        if Instant::now() >= deadline {
            let _ = child.kill();
            let _ = child.wait();
            return Err(StartError::Timeout);
        }
        std::thread::sleep(Duration::from_millis(50));
    }
}

fn attached(addr: &str, h: Health) -> Backend {
    Backend {
        mode: Mode::Attached,
        addr: connect_addr(addr),
        console_addr: h.console_addr.as_deref().map(connect_addr),
        version: h.version,
        events_token: None,
        child: None,
    }
}

fn attach_to_holder(dir: &Path) -> Option<Backend> {
    let data = fs::read(dir.join("dashbord.lock")).ok()?;
    let h: Holder = serde_json::from_slice(&data).ok()?;
    if h.pid <= 0 || h.addr.is_empty() {
        return None;
    }
    match probe(&connect_addr(&h.addr), dir) {
        Probe::Ours(health) => Some(attached(&h.addr, health)),
        _ => None,
    }
}

fn probe(addr: &str, dir: &Path) -> Probe {
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_millis(400))
        .build();
    match agent.get(&format!("http://{addr}/api/health")).call() {
        Ok(resp) => match resp.into_json::<Health>() {
            Ok(h) if h.ok && h.app == "dashbord" && same_data_dir(&h, dir) => Probe::Ours(h),
            _ => Probe::Foreign,
        },
        Err(ureq::Error::Transport(t)) if t.kind() == ureq::ErrorKind::ConnectionFailed => {
            Probe::Free
        }
        Err(_) => Probe::Foreign,
    }
}

fn same_data_dir(h: &Health, dir: &Path) -> bool {
    // A Dashbord older than the desktop shell publishes no identity and takes no data directory
    // lock. Attaching to it is the safe guess: a wrong guess only shows another data directory,
    // while starting a second backend next to it could mean two writers on one database.
    if h.data_dir.is_none() && h.data_dir_id.is_none() {
        return true;
    }
    if let Some(d) = &h.data_dir {
        return clean_abs(Path::new(d)) == clean_abs(dir);
    }
    h.data_dir_id.as_deref() == Some(dir_id(dir).as_str())
}

/// Mirrors internal/datadir.ID: first 16 hex digits of SHA-256 of the cleaned absolute path.
pub fn dir_id(dir: &Path) -> String {
    let sum = Sha256::digest(clean_abs(dir).as_bytes());
    sum.iter().take(8).map(|b| format!("{b:02x}")).collect()
}

/// Lexically cleaned absolute path, like Go's filepath.Abs (no symlink resolution).
fn clean_abs(p: &Path) -> String {
    let abs = if p.is_absolute() {
        p.to_path_buf()
    } else {
        std::env::current_dir().unwrap_or_default().join(p)
    };
    let mut parts: Vec<String> = Vec::new();
    for c in abs.components() {
        match c {
            Component::Normal(s) => parts.push(s.to_string_lossy().into_owned()),
            Component::ParentDir => {
                parts.pop();
            }
            _ => {}
        }
    }
    format!("/{}", parts.join("/"))
}

/// Turns a listen address into one to connect to: an unspecified host means loopback.
fn connect_addr(listen: &str) -> String {
    let Some((host, port)) = listen.rsplit_once(':') else {
        return listen.to_string();
    };
    match host.trim_matches(|c| c == '[' || c == ']') {
        "" | "0.0.0.0" | "::" => format!("127.0.0.1:{port}"),
        _ => listen.to_string(),
    }
}

fn is_bindable(addr: &str) -> bool {
    addr.to_socket_addrs()
        .ok()
        .and_then(|mut it| it.next())
        .is_some_and(|sa: SocketAddr| TcpListener::bind(sa).is_ok())
}

fn free_addr() -> Result<String, StartError> {
    let l = TcpListener::bind("127.0.0.1:0").map_err(StartError::Io)?;
    let port = l.local_addr().map_err(StartError::Io)?.port();
    Ok(format!("127.0.0.1:{port}"))
}

fn pick_console_addr(last: Option<&str>) -> String {
    if let Some(a) = last.filter(|a| is_bindable(a)) {
        return a.to_string();
    }
    let default = format!("127.0.0.1:{DEFAULT_CONSOLE_PORT}");
    if is_bindable(&default) {
        return default;
    }
    free_addr().unwrap_or_else(|_| "off".into())
}

/// The bundled Go binary sits next to the desktop executable (Tauri `externalBin`).
/// `DASHBORD_DESKTOP_BACKEND` overrides it for development.
fn backend_binary() -> PathBuf {
    if let Some(p) = std::env::var_os("DASHBORD_DESKTOP_BACKEND").filter(|v| !v.is_empty()) {
        return PathBuf::from(p);
    }
    let exe = std::env::current_exe().unwrap_or_default();
    // Named dashbord-backend (not dashbord) so a package never collides with a CLI install in /usr/bin.
    exe.parent()
        .unwrap_or(Path::new("."))
        .join("dashbord-backend")
}

fn random_token() -> String {
    use rand::RngCore;
    let mut b = [0u8; 32];
    rand::rngs::OsRng.fill_bytes(&mut b);
    b.iter().map(|x| format!("{x:02x}")).collect()
}

/// Child fd numbers for the secrets (see cmd/dashbord: --master-key-fd, --events-token-fd).
#[cfg(unix)]
const MASTER_KEY_FD: i32 = 3;
#[cfg(unix)]
const EVENTS_TOKEN_FD: i32 = 4;

/// A pipe whose read end the child inherits; the data is written and the write end closed before
/// the spawn (a pipe buffer holds far more than these few bytes).
#[cfg(unix)]
fn secret_pipe(data: &[u8]) -> std::io::Result<std::os::fd::OwnedFd> {
    use std::io::Write;
    let (r, w) = nix::unistd::pipe().map_err(std::io::Error::from)?;
    let mut w = File::from(w);
    w.write_all(data)?;
    drop(w);
    Ok(r)
}

fn spawn(
    dir: &Path,
    addr: &str,
    console: &str,
    master_key: Option<&[u8]>,
    events_token: &str,
) -> Result<Child, StartError> {
    let bin = backend_binary();
    if !bin.is_file() {
        return Err(StartError::NoBinary(bin));
    }
    let log = open_log().map_err(StartError::Io)?;
    let err_log = log.try_clone().map_err(StartError::Io)?;
    let mut cmd = Command::new(&bin);
    cmd.arg(format!("--parent-pid={}", std::process::id()))
        .env("DASHBORD_DATA_DIR", dir)
        .env("DASHBORD_ADDR", addr)
        .env("DASHBORD_PROXYD_CONSOLE_ADDR", console)
        .stdin(Stdio::null())
        .stdout(Stdio::from(log))
        .stderr(Stdio::from(err_log));
    #[cfg(unix)]
    {
        use command_fds::{CommandFdExt, FdMapping};
        let mut maps = vec![FdMapping {
            parent_fd: secret_pipe(events_token.as_bytes()).map_err(StartError::Io)?,
            child_fd: EVENTS_TOKEN_FD,
        }];
        cmd.arg(format!("--events-token-fd={EVENTS_TOKEN_FD}"));
        if let Some(key) = master_key {
            maps.push(FdMapping {
                parent_fd: secret_pipe(key).map_err(StartError::Io)?,
                child_fd: MASTER_KEY_FD,
            });
            cmd.arg(format!("--master-key-fd={MASTER_KEY_FD}"));
        }
        cmd.fd_mappings(maps)
            .map_err(|_| StartError::Io(std::io::Error::other("fd mapping collision")))?;
    }
    #[cfg(not(unix))]
    let _ = (master_key, events_token);
    cmd.spawn().map_err(StartError::Io)
}

/// Opens the backend log for appending, rotating it first when it grew past 5 MiB
/// (desktop-sidecar.log → .1 → .2 → .3).
fn open_log() -> std::io::Result<File> {
    let path = log_path();
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)?;
    }
    if fs::metadata(&path).is_ok_and(|m| m.len() > LOG_MAX_BYTES) {
        let name = |i: usize| PathBuf::from(format!("{}.{i}", path.display()));
        let _ = fs::remove_file(name(LOG_KEEP));
        for i in (1..LOG_KEEP).rev() {
            let _ = fs::rename(name(i), name(i + 1));
        }
        let _ = fs::rename(&path, name(1));
    }
    OpenOptions::new().create(true).append(true).open(path)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn dir_id_matches_go() {
        // Value produced by internal/datadir.ID for the same path.
        assert_eq!(dir_id(Path::new("/home/u/.dashbord")), "5e1e52d6a3bb70ca");
        assert_eq!(
            dir_id(Path::new("/home/u/x/../.dashbord/")),
            "5e1e52d6a3bb70ca"
        );
    }

    #[test]
    fn legacy_backend_without_identity_is_attachable() {
        let legacy = Health {
            ok: true,
            app: "dashbord".into(),
            ..Default::default()
        };
        assert!(same_data_dir(&legacy, Path::new("/home/u/.dashbord")));
        let other = Health {
            data_dir_id: Some("0000000000000000".into()),
            ..legacy.clone()
        };
        assert!(!same_data_dir(&other, Path::new("/home/u/.dashbord")));
        let plain = Health {
            data_dir: Some("/home/u/.dashbord/".into()),
            ..legacy
        };
        assert!(same_data_dir(&plain, Path::new("/home/u/x/../.dashbord")));
    }

    #[test]
    fn connect_addr_maps_unspecified_hosts() {
        assert_eq!(connect_addr("0.0.0.0:9527"), "127.0.0.1:9527");
        assert_eq!(connect_addr(":9527"), "127.0.0.1:9527");
        assert_eq!(connect_addr("[::]:9527"), "127.0.0.1:9527");
        assert_eq!(connect_addr("127.0.0.1:9600"), "127.0.0.1:9600");
    }
}
