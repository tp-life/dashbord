//! IPC commands (docs/plans/desktop-app.md §5.2).
//!
//! - `splash_*`: the bundled splash page only (capabilities/splash.json, local content).
//! - `desktop_*`: the panel page (capabilities/panel.json, remote http://127.0.0.1:* /
//!   http://localhost:*). Frontend plugins share that origin, so the set is deliberately small:
//!   nothing reads files, runs programs or returns secrets, and anything that changes how the master
//!   key is stored asks the user in a native dialog a page cannot fake. Every command also checks
//!   the caller's top-level page with `panel_guard`, so a window navigated to a connector page
//!   (/x/…, /connectors-ui/…, /connectors-embed/…) gets nothing. Sandboxed connector iframes send
//!   `Origin: null` and are rejected by Tauri before reaching here.

use std::path::PathBuf;
use std::sync::atomic::Ordering;
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use tauri::{AppHandle, Manager, State, Url, Webview};
use tauri_plugin_autostart::ManagerExt as _;
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
use tauri_plugin_opener::OpenerExt;

use crate::config::{self, KeyStorage, Settings};
use crate::sidecar::{self, Mode};
use crate::state::{Phase, Shared};
use crate::{keychain, shortcut, window};

// ---------------------------------------------------------------- splash

#[tauri::command]
pub fn splash_status(shared: State<'_, Arc<Shared>>) -> Phase {
    shared
        .phase
        .lock()
        .map(|p| p.clone())
        .unwrap_or(Phase::Starting)
}

#[tauri::command]
pub fn splash_retry(app: AppHandle) {
    crate::start_backend(app);
}

#[tauri::command]
pub fn splash_open_log(app: AppHandle) -> Result<(), String> {
    app.opener()
        .open_path(sidecar::log_path().to_string_lossy(), None::<&str>)
        .map_err(|e| e.to_string())
}

// ---------------------------------------------------------------- panel

const BLOCKED_PREFIXES: [&str; 3] = ["/x/", "/connectors-ui/", "/connectors-embed/"];

/// Allows only the panel itself as the caller's top-level page.
fn panel_guard(webview: &Webview, shared: &Shared) -> Result<(), String> {
    let url = webview.url().map_err(|e| e.to_string())?;
    let origin = url.origin().ascii_serialization();
    if shared.panel_origin().as_deref() != Some(origin.as_str()) {
        return Err("仅限 Dashbord 面板页面调用".into());
    }
    if BLOCKED_PREFIXES.iter().any(|p| url.path().starts_with(p)) {
        return Err("连接器页面不能调用桌面端能力".into());
    }
    Ok(())
}

#[derive(Serialize)]
pub struct KeychainInfo {
    storage: KeyStorage,
    /// Whether migrating is possible now; `reason` says why not.
    can_migrate: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    reason: Option<String>,
}

#[derive(Serialize)]
pub struct EventsInfo {
    connected: bool,
    needs_auth: bool,
    /// Seconds the backend connection has been down (0 when connected).
    down_secs: u64,
}

#[derive(Serialize)]
pub struct DesktopInfo {
    platform: &'static str,
    wayland: bool,
    version: String,
    mode: Option<&'static str>,
    addr: Option<String>,
    backend_version: Option<String>,
    log_path: String,
    data_dir: String,
    shortcut: crate::state::ShortcutStatus,
    events: EventsInfo,
    update: Option<crate::state::UpdateInfo>,
    autostart: bool,
    headless_service: Option<String>,
}

#[tauri::command]
pub fn desktop_get_info(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<DesktopInfo, String> {
    panel_guard(&webview, &shared)?;
    let (mode, addr, backend_version) = match shared
        .backend
        .lock()
        .ok()
        .as_deref()
        .and_then(|b| b.as_ref())
    {
        Some(b) => (
            Some(match b.mode {
                Mode::Managed => "managed",
                Mode::Attached => "attached",
            }),
            Some(b.addr.clone()),
            b.version.clone(),
        ),
        None => (None, None, None),
    };
    let ev = shared.events.lock().map(|e| e.clone()).unwrap_or_default();
    Ok(DesktopInfo {
        platform: window::platform(),
        wayland: shortcut::is_wayland(),
        version: app.package_info().version.to_string(),
        mode,
        addr,
        backend_version,
        log_path: sidecar::log_path().display().to_string(),
        data_dir: config::data_dir().display().to_string(),
        shortcut: shared
            .shortcut
            .lock()
            .map(|s| s.clone())
            .unwrap_or_default(),
        events: EventsInfo {
            connected: ev.connected,
            needs_auth: ev.needs_auth,
            down_secs: ev.down_since.map(|t| t.elapsed().as_secs()).unwrap_or(0),
        },
        update: shared.update.lock().ok().and_then(|u| u.clone()),
        autostart: app.autolaunch().is_enabled().unwrap_or(false),
        headless_service: headless_service(),
    })
}

/// A systemd / launchd registration of the Go backend (internal/autostart), if any.
pub fn headless_service() -> Option<String> {
    let home = dirs::home_dir().unwrap_or_default();
    let candidates: Vec<PathBuf> = if cfg!(target_os = "macos") {
        vec![
            home.join("Library/LaunchAgents/com.dashbord.panel.plist"),
            home.join("Library/LaunchAgents/com.local.dashbord.plist"),
        ]
    } else {
        vec![
            home.join(".config/systemd/user/dashbord.service"),
            PathBuf::from("/etc/systemd/system/dashbord.service"),
        ]
    };
    candidates
        .into_iter()
        .find(|p| p.exists())
        .map(|p| p.display().to_string())
}

#[derive(Deserialize)]
pub struct PickArgs {
    #[serde(default)]
    directory: bool,
    title: Option<String>,
    default_path: Option<String>,
}

/// Native file / folder chooser. Returns the chosen path only; nothing is read.
#[tauri::command]
pub async fn desktop_pick_path(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    args: PickArgs,
) -> Result<Option<String>, String> {
    panel_guard(&webview, &shared)?;
    let mut d = app.dialog().file();
    if let Some(w) = app.get_webview_window(window::MAIN) {
        d = d.set_parent(&w);
    }
    if let Some(t) = args.title.filter(|t| !t.is_empty()) {
        d = d.set_title(t);
    }
    if let Some(p) = args.default_path.filter(|p| !p.is_empty()) {
        let p = config::expand_home(&p);
        if p.is_dir() {
            d = d.set_directory(p);
        } else if let Some(parent) = p.parent().filter(|x| x.is_dir()) {
            d = d.set_directory(parent);
        }
    }
    let picked = if args.directory {
        d.blocking_pick_folder()
    } else {
        d.blocking_pick_file()
    };
    Ok(picked
        .and_then(|f| f.into_path().ok())
        .map(|p| p.display().to_string()))
}

#[tauri::command]
pub fn desktop_open_external(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    url: String,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let u = Url::parse(&url).map_err(|_| "无效的链接".to_string())?;
    if !matches!(u.scheme(), "http" | "https" | "mailto") {
        return Err("只能打开 http / https / mailto 链接".into());
    }
    app.opener()
        .open_url(u.as_str(), None::<&str>)
        .map_err(|e| e.to_string())
}

#[tauri::command]
pub fn desktop_open_proxyd_console(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let origin = shared.console_origin().ok_or("proxyd 控制台代理未启用")?;
    let u = Url::parse(&format!("{origin}/")).map_err(|e| e.to_string())?;
    if !matches!(
        u.host_str(),
        Some("127.0.0.1") | Some("localhost") | Some("::1")
    ) {
        return Err("proxyd 控制台只允许本机地址".into());
    }
    window::open_console(&app, u);
    Ok(())
}

#[tauri::command]
pub fn desktop_open_log(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    app.opener()
        .open_path(sidecar::log_path().to_string_lossy(), None::<&str>)
        .map_err(|e| e.to_string())
}

#[tauri::command]
pub fn desktop_get_settings(
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<Settings, String> {
    panel_guard(&webview, &shared)?;
    Ok(config::load().settings)
}

#[derive(Deserialize)]
pub struct SaveArgs {
    settings: Settings,
    autostart: Option<bool>,
}

#[tauri::command]
pub fn desktop_save_settings(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    args: SaveArgs,
) -> Result<Settings, String> {
    panel_guard(&webview, &shared)?;
    let mut s = args.settings;
    s.shortcut = s.shortcut.trim().chars().take(64).collect();
    s.download_dir = s.download_dir.trim().to_string();
    config::update(|c| c.settings = s.clone());
    if let Some(on) = args.autostart {
        let al = app.autolaunch();
        let r = if on { al.enable() } else { al.disable() };
        r.map_err(|e| format!("开机启动设置失败：{e}"))?;
    }
    shortcut::apply(&app);
    crate::refresh_tray(&app);
    Ok(config::load().settings)
}

/// Largest dropped file handed to the page in one piece.
const MAX_DROP_BYTES: u64 = 1 << 30;

/// Contents of file `index` of the last native file drop (Linux, filedrop.rs). Only paths the user
/// just dropped are readable, each once.
#[tauri::command]
pub fn desktop_read_drop(
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    index: usize,
) -> Result<tauri::ipc::Response, String> {
    panel_guard(&webview, &shared)?;
    let path = {
        let mut d = shared.dropped.lock().map_err(|e| e.to_string())?;
        let p = d.get_mut(index).ok_or("没有可读取的拖入文件")?;
        std::mem::take(p)
    };
    if path.as_os_str().is_empty() {
        return Err("该文件已读取过".into());
    }
    let len = std::fs::metadata(&path).map_err(|e| e.to_string())?.len();
    if len > MAX_DROP_BYTES {
        return Err(format!("文件过大（{} MB），请改用上传按钮", len >> 20));
    }
    std::fs::read(&path)
        .map(tauri::ipc::Response::new)
        .map_err(|e| format!("读取 {} 失败：{e}", path.display()))
}

/// The page's DesktopBridge mounted: run a route queued while the panel was loading (a deep link
/// or notification that started the app).
/// 主面板传入应用 app、调用窗口 webview、共享状态 shared 和可选的外部页面就绪标志 market_ready。
/// 返回成功或来源校验错误。该标志只影响托盘与快捷键，数据访问仍由宿主代理授权。
#[tauri::command]
pub fn desktop_bridge_ready(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    market_ready: Option<bool>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let ready = market_ready.unwrap_or(false);
    if shared.market_ready.swap(ready, Ordering::SeqCst) != ready {
        crate::refresh_tray(&app);
        shortcut::apply(&app);
        // 穿透中的窗口失去托盘恢复入口前必须退出，否则停用后会留下无法操作的悬浮窗。
        if !ready {
            for label in ["market-float", "market"] {
                if let Some(w) = app.get_webview_window(label) {
                    let _ = w.set_ignore_cursor_events(false);
                    let _ = w.close();
                }
            }
        }
    }
    shared
        .bridge_ready
        .store(true, std::sync::atomic::Ordering::SeqCst);
    window::flush_pending_route(&app, &shared);
    if app
        .get_webview_window(window::MAIN)
        .and_then(|w| w.is_visible().ok())
        == Some(false)
    {
        window::notify_visibility(&app, true);
    }
    Ok(())
}

/// Attached mode with a panel password: after sign-in the page mints an events-only token
/// (POST /api/auth/events-token) and hands it over, so tray notifications keep working.
#[tauri::command]
pub fn desktop_set_auth_token(
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
    token: Option<String>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let token = token
        .map(|t| t.trim().to_string())
        .filter(|t| !t.is_empty() && t.len() <= 256);
    if let Ok(mut e) = shared.events.lock() {
        e.page_token = token;
        e.needs_auth = false;
    }
    Ok(())
}

/// Attached backend went away: start the bundled one instead (user-initiated, see plan §4.3).
#[tauri::command]
pub fn desktop_takeover(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    if shared.mode() != Some(Mode::Attached) {
        return Err("当前不是附着模式".into());
    }
    if shared.events.lock().map(|e| e.connected).unwrap_or(false) {
        return Err("后端仍在运行，无需接管".into());
    }
    if let Ok(mut b) = shared.backend.lock() {
        *b = None;
    }
    crate::start_backend(app);
    Ok(())
}

// ---------------------------------------------------------------- key ring (§7)

#[tauri::command]
pub async fn desktop_keychain_status(
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<KeychainInfo, String> {
    panel_guard(&webview, &shared)?;
    let storage = config::load().key_storage;
    let reason = match storage {
        KeyStorage::Keychain => None,
        KeyStorage::File => migrate_blocker(&shared),
    };
    Ok(KeychainInfo {
        storage,
        can_migrate: reason.is_none(),
        reason,
    })
}

fn migrate_blocker(shared: &Shared) -> Option<String> {
    if shared.mode() != Some(Mode::Managed) {
        return Some("仅在桌面端内置托管后端时可迁移（当前附着的是外部常驻服务）".into());
    }
    if let Some(svc) = headless_service() {
        return Some(format!(
            "检测到无头常驻服务（{svc}）。它需要从 master.key 读取主密钥，与钥匙串模式互斥：请先在「常规与本机 › 开机自动启动」中关闭"
        ));
    }
    if !keychain::key_path().exists() {
        return Some("找不到 master.key".into());
    }
    keychain::self_test().err()
}

fn confirm(app: &AppHandle, title: &str, text: &str, ok: &str) -> bool {
    let mut d = app
        .dialog()
        .message(text)
        .title(title)
        .kind(MessageDialogKind::Warning)
        .buttons(MessageDialogButtons::OkCancelCustom(
            ok.into(),
            "取消".into(),
        ));
    if let Some(w) = app.get_webview_window(window::MAIN) {
        d = d.parent(&w);
    }
    d.blocking_show()
}

struct Busy<'a>(&'a Shared);
impl Drop for Busy<'_> {
    fn drop(&mut self) {
        self.0.busy.store(false, Ordering::SeqCst);
    }
}
fn busy(shared: &Shared) -> Result<Busy<'_>, String> {
    if shared.busy.swap(true, Ordering::SeqCst) {
        return Err("另一项钥匙串操作正在进行".into());
    }
    Ok(Busy(shared))
}

/// Restarts the managed backend (with the key ring key when given) and waits until it is ready.
fn restart_backend(app: &AppHandle, shared: &Shared, key: Option<&[u8]>) -> Result<(), String> {
    shared.stop_backend();
    std::thread::sleep(Duration::from_millis(200));
    let b = sidecar::start(key).map_err(|e| e.to_string())?;
    if b.mode != Mode::Managed {
        return Err("重启后附着到了其他后端进程，已中止".into());
    }
    let url = b.panel_url();
    shared.set_backend(b);
    shared.set_phase(Phase::Ready);
    crate::refresh_tray(app);
    if let (Some(w), Ok(u)) = (app.get_webview_window(window::MAIN), Url::parse(&url)) {
        let _ = w.navigate(u);
    }
    Ok(())
}

#[tauri::command]
pub async fn desktop_keychain_migrate(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let shared = shared.inner().clone();
    let _busy = busy(&shared)?;
    if let Some(r) = migrate_blocker(&shared) {
        return Err(r);
    }
    let text = "将把主密钥 master.key 移入系统钥匙串，并在验证成功后删除磁盘上的 master.key。\n\n\
        迁移后：\n· 只有桌面端能启动后端；命令行与 systemd / launchd 无头服务将拒绝启动，直到导出回文件；\n\
        · 整机备份 ~/.dashbord 时不再包含主密钥，恢复前请先导出回文件；\n\
        · 换机或重装系统需要连同系统钥匙串一起迁移，否则已加密的凭据无法解密。\n\n后端会短暂重启。";
    if !confirm(&app, "把主密钥迁移到系统钥匙串？", text, "迁移") {
        return Err("已取消".into());
    }
    let key = keychain::copy_file_to_keyring()?;
    if let Err(e) = restart_backend(&app, &shared, Some(&key)) {
        keychain::abort_migrate();
        let _ = restart_backend(&app, &shared, None);
        return Err(format!(
            "使用钥匙串中的主密钥启动后端失败，已恢复为文件模式：{e}"
        ));
    }
    keychain::finish_migrate()
}

#[tauri::command]
pub async fn desktop_keychain_revert(
    app: AppHandle,
    webview: Webview,
    shared: State<'_, Arc<Shared>>,
) -> Result<(), String> {
    panel_guard(&webview, &shared)?;
    let shared = shared.inner().clone();
    let _busy = busy(&shared)?;
    if config::load().key_storage != KeyStorage::Keychain {
        return Err("主密钥当前已保存在 master.key 文件中".into());
    }
    let text =
        "将把系统钥匙串中的主密钥写回 ~/.dashbord/master.key（权限 0600），并从钥匙串中删除。\n\
        之后命令行与无头服务可以正常启动。后端会短暂重启。";
    if !confirm(&app, "导出主密钥回 master.key 文件？", text, "导出") {
        return Err("已取消".into());
    }
    keychain::restore_file()?;
    restart_backend(&app, &shared, None)?;
    keychain::finish_revert();
    Ok(())
}
