//! The main window, the proxyd console window, link routing and downloads
//! (docs/plans/desktop-app.md §5.1, §6.1).

use std::path::{Path, PathBuf};
use std::sync::Arc;

use tauri::webview::{DownloadEvent, NewWindowResponse, PageLoadEvent};
use tauri::{
    AppHandle, LogicalPosition, LogicalSize, Manager, Url, WebviewUrl, WebviewWindow,
    WebviewWindowBuilder, Wry,
};
use tauri_plugin_opener::OpenerExt;

use crate::config::{self, WindowState};
use crate::state::Shared;

pub const MAIN: &str = "main";
pub const CONSOLE: &str = "proxyd-console";

/// Runs in the top frame of every page. wry's navigation callback cannot tell frames apart, so it
/// has to let iframes (RSS readers, video embeds, connector pages) load any web URL; top-level
/// clicks on cross-origin links are turned into new-window requests here instead, which
/// `on_new_window` hands to the system browser. Same-origin links are untouched.
///
/// It also marks <html data-desktop="macos|linux"> before the page renders, so the panel can lay
/// out around the macOS overlay title bar without a flash (web/src/shell/desktop.ts).
const INIT_SCRIPT: &str = r#"(function () {
  if (window.top !== window) return;
  document.documentElement.dataset.desktop = __PLATFORM__;
  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target && e.target.closest ? e.target.closest('a[href]') : null;
    if (!a || a.hasAttribute('download')) return;
    if (a.target && a.target !== '_self' && a.target !== '_top') return;
    var u;
    try { u = new URL(a.href, location.href); } catch (_) { return; }
    if (u.origin === location.origin || !/^(https?|mailto):$/.test(u.protocol)) return;
    e.preventDefault();
    window.open(u.href, '_blank');
  }, true);
  // Tauri's built-in drag handler only checks e.target.hasAttribute('data-tauri-drag-region') and
  // does not walk up the DOM tree, so nested non-interactive wrappers inside a title bar swallow
  // drags (especially noticeable with macOS overlay title bars). Delegate for descendant hits.
  var NO_DRAG = 'a,button,input,textarea,select,option,label,summary,form,[role="button"],[role="menuitem"],[role="menuitemradio"],[role="menuitemcheckbox"],[role="menu"],[role="dialog"],[role="listbox"],[role="tab"],[role="switch"],[contenteditable],[draggable="true"],[data-no-drag],.ui-pop,.ui-glass-menu';
  document.addEventListener('mousedown', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.buttons !== 1) return;
    var t = e.target;
    if (!(t instanceof Element) || t.hasAttribute('data-tauri-drag-region')) return;
    var drag = t.closest('[data-tauri-drag-region]');
    if (!drag) return;
    var block = t.closest(NO_DRAG);
    if (block && drag.contains(block)) return;
    var inv = window.__TAURI_INTERNALS__ && window.__TAURI_INTERNALS__.invoke;
    if (!inv) return;
    e.preventDefault();
    inv(e.detail === 2 ? 'plugin:window|internal_toggle_maximize' : 'plugin:window|start_dragging').catch(function () {});
  });
})();"#;

fn origin(u: &Url) -> String {
    u.origin().ascii_serialization()
}

pub fn create_main(app: &AppHandle, shared: Arc<Shared>) -> tauri::Result<WebviewWindow> {
    let saved = config::load().window;
    let nav_shared = shared.clone();
    let load_shared = shared.clone();
    let new_shared = shared.clone();
    let nav_app = app.clone();
    let new_app = app.clone();

    let mut b = WebviewWindowBuilder::new(app, MAIN, WebviewUrl::App("index.html".into()))
        .title("Dashbord")
        .min_inner_size(900.0, 600.0)
        .inner_size(1360.0, 860.0)
        // Leave file drops to the page (note images, collect uploads, imports); on Linux
        // filedrop.rs supplies the files WebKitGTK withholds.
        .disable_drag_drop_handler()
        // Top frame only.
        .initialization_script(INIT_SCRIPT.replace("__PLATFORM__", &format!("{:?}", platform())))
        .on_navigation(move |url| allow_navigation(&nav_app, &nav_shared, url))
        .on_new_window(move |url, _features| {
            route_new_window(&new_app, &new_shared, url);
            NewWindowResponse::Deny
        })
        .on_page_load(move |_, p| {
            if p.event() == PageLoadEvent::Started {
                load_shared
                    .bridge_ready
                    .store(false, std::sync::atomic::Ordering::SeqCst);
            }
        })
        .on_download(handle_download);

    #[cfg(target_os = "macos")]
    {
        // Immersive title bar; the page keeps the traffic lights clear and provides drag regions.
        b = b
            .title_bar_style(tauri::TitleBarStyle::Overlay)
            .hidden_title(true);
    }

    match saved.filter(|s| fits_a_monitor(app, s)) {
        Some(s) => {
            b = b
                .inner_size(s.width, s.height)
                .position(s.x, s.y)
                .maximized(s.maximized);
        }
        None => b = b.center(),
    }
    b.build()
}

/// Navigation policy for the main window's frames (see INIT_SCRIPT for why web URLs pass).
fn allow_navigation(app: &AppHandle, shared: &Shared, url: &Url) -> bool {
    match url.scheme() {
        // Bundled splash page (tauri://localhost, or http://tauri.localhost on some platforms).
        "tauri" | "about" | "data" | "blob" => true,
        "http" | "https" => {
            if url.host_str() == Some("tauri.localhost") {
                return true;
            }
            let o = origin(url);
            if shared.console_origin().as_deref() == Some(o.as_str())
                && shared.panel_origin().is_some()
            {
                // The console is only ever opened in its own window.
                open_console(app, url.clone());
                return false;
            }
            true
        }
        "mailto" => {
            let _ = app.opener().open_url(url.as_str(), None::<&str>);
            false
        }
        _ => false,
    }
}

/// window.open / target=_blank: the proxyd console gets its own window, everything else (other
/// sites, and panel pages, which work in any browser) opens in the system browser.
fn route_new_window(app: &AppHandle, shared: &Shared, url: Url) {
    if shared.console_origin().as_deref() == Some(origin(&url).as_str()) {
        open_console(app, url);
        return;
    }
    if matches!(url.scheme(), "http" | "https" | "mailto") {
        let _ = app.opener().open_url(url.as_str(), None::<&str>);
    }
}

/// Opens or focuses the proxyd console window. It shares the main window's cookie store, so the
/// panel session signs it in (single-sign-on proxy on the console port).
pub fn open_console(app: &AppHandle, url: Url) {
    let app = app.clone();
    // Window creation must not happen inside a webview callback on every platform.
    std::thread::spawn(move || {
        if let Some(w) = app.get_webview_window(CONSOLE) {
            let _ = w.navigate(url);
            let _ = w.show();
            let _ = w.set_focus();
            return;
        }
        let res = WebviewWindowBuilder::new(&app, CONSOLE, WebviewUrl::External(url))
            .title("proxyd 控制台")
            .inner_size(1280.0, 820.0)
            .center()
            .build();
        if let Err(e) = res {
            eprintln!("[desktop] open proxyd console: {e}");
        }
    });
}

/// Saves downloads into the system Downloads folder (WebViews have no download UI of their own).
fn handle_download(webview: tauri::Webview<Wry>, event: DownloadEvent<'_>) -> bool {
    match event {
        DownloadEvent::Requested { url, destination } => {
            let dir = config::download_dir();
            let _ = std::fs::create_dir_all(&dir);
            let name = destination
                .file_name()
                .map(|n| n.to_string_lossy().into_owned())
                .filter(|n| !n.is_empty())
                .or_else(|| {
                    url.path_segments()
                        .and_then(|mut s| s.next_back().map(str::to_string))
                        .filter(|n| !n.is_empty())
                })
                .unwrap_or_else(|| "download".into());
            *destination = unique_path(&dir, &sanitize(&name));
            true
        }
        DownloadEvent::Finished { path, success, .. } => {
            let msg = match (success, path) {
                (true, Some(p)) => format!("已下载到 {}", p.display()),
                (true, None) => "下载完成（已保存到「下载」文件夹）".to_string(),
                (false, _) => "下载失败".to_string(),
            };
            toast(&webview, &msg);
            true
        }
        _ => true,
    }
}

fn sanitize(name: &str) -> String {
    let n: String = name
        .chars()
        .map(|c| {
            if c == '/' || c == '\\' || c == '\0' {
                '_'
            } else {
                c
            }
        })
        .collect();
    let n = n.trim().trim_start_matches('.').to_string();
    if n.is_empty() {
        "download".into()
    } else {
        n
    }
}

fn unique_path(dir: &Path, name: &str) -> PathBuf {
    let first = dir.join(name);
    if !first.exists() {
        return first;
    }
    let (stem, ext) = match name.rsplit_once('.') {
        Some((s, e)) if !s.is_empty() => (s.to_string(), format!(".{e}")),
        _ => (name.to_string(), String::new()),
    };
    (1..10_000)
        .map(|i| dir.join(format!("{stem} ({i}){ext}")))
        .find(|p| !p.exists())
        .unwrap_or(first)
}

/// A transient message in the page (system notifications arrive in Phase 2).
fn toast(webview: &tauri::Webview<Wry>, msg: &str) {
    let js = format!(
        r#"(function(m){{var d=document.createElement('div');d.textContent=m;d.style.cssText='position:fixed;z-index:2147483647;left:50%;bottom:24px;transform:translateX(-50%);padding:8px 14px;border-radius:8px;background:rgba(20,20,20,.88);color:#fff;font:13px system-ui,sans-serif;box-shadow:0 4px 16px rgba(0,0,0,.25)';document.body.appendChild(d);setTimeout(function(){{d.remove()}},4000)}})({})"#,
        serde_json::to_string(msg).unwrap_or_default()
    );
    let _ = webview.eval(&js);
}

fn fits_a_monitor(app: &AppHandle, s: &WindowState) -> bool {
    if s.width < 200.0 || s.height < 200.0 {
        return false;
    }
    let Ok(monitors) = app.available_monitors() else {
        return false;
    };
    monitors.iter().any(|m| {
        let sf = m.scale_factor();
        let p: LogicalPosition<f64> = m.position().to_logical(sf);
        let z: LogicalSize<f64> = m.size().to_logical(sf);
        // The window's top-left 100×40 must be on this monitor, so its title bar is reachable.
        s.x >= p.x - 50.0
            && s.y >= p.y
            && s.x + 100.0 <= p.x + z.width
            && s.y + 40.0 <= p.y + z.height
    })
}

/// Records the main window geometry in desktop.json.
pub fn save_state(window: &WebviewWindow) {
    let Ok(sf) = window.scale_factor() else {
        return;
    };
    let maximized = window.is_maximized().unwrap_or(false);
    let prev = config::load().window;
    let geometry = if maximized {
        // Keep the restored geometry from before maximizing.
        prev.map(|p| (p.width, p.height, p.x, p.y))
    } else {
        match (window.inner_size(), window.outer_position()) {
            (Ok(size), Ok(pos)) => {
                let z: LogicalSize<f64> = size.to_logical(sf);
                let p: LogicalPosition<f64> = pos.to_logical(sf);
                Some((z.width, z.height, p.x, p.y))
            }
            _ => None,
        }
    };
    if let Some((width, height, x, y)) = geometry {
        config::update(|c| {
            c.window = Some(WindowState {
                width,
                height,
                x,
                y,
                maximized,
            })
        });
    }
}

pub fn show_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
    }
    notify_visibility(app, false);
}

pub fn toggle_main(app: &AppHandle) {
    if main_focused(app) {
        hide_main(app);
    } else {
        show_main(app);
    }
}

pub fn platform() -> &'static str {
    if cfg!(target_os = "macos") {
        "macos"
    } else {
        "linux"
    }
}

pub fn main_focused(app: &AppHandle) -> bool {
    let shared = app.state::<Arc<Shared>>();
    shared
        .main_focused
        .load(std::sync::atomic::Ordering::SeqCst)
        && app
            .get_webview_window(MAIN)
            .and_then(|w| w.is_visible().ok())
            .unwrap_or(false)
}

/// Hides the main window (remembering its geometry).
pub fn hide_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(MAIN) {
        save_state(&w);
        let _ = w.hide();
    }
    app.state::<Arc<Shared>>()
        .main_focused
        .store(false, std::sync::atomic::Ordering::SeqCst);
    notify_visibility(app, true);
}

/// Tells the page when the main window is hidden to or restored from the tray so timers and
/// animations pause reliably on macOS WKWebView even if `document.hidden` does not flip.
pub fn notify_visibility(app: &AppHandle, hidden: bool) {
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.eval(format!(
            "window.dispatchEvent(new CustomEvent('dashbord-desktop:visibility',{{detail:{{hidden:{hidden}}}}}))"
        ));
    }
}

/// Shows the window and opens the ⌘K command palette (the page listens, see desktop.ts).
pub fn open_palette(app: &AppHandle) {
    show_main(app);
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.eval("window.dispatchEvent(new CustomEvent('dashbord-desktop:command'))");
    }
}

/// Opens an activity link ({module, tab, ref}) through the page's own openLink, which also selects
/// the referenced entity. Queues the full link (preserving `ref`) while the panel is not loaded.
pub fn open_link(app: &AppHandle, shared: &Shared, link: &serde_json::Value) {
    show_main(app);
    if !shared
        .bridge_ready
        .load(std::sync::atomic::Ordering::SeqCst)
    {
        if let Ok(mut p) = shared.pending_nav.lock() {
            *p = Some(crate::state::PendingNav {
                link: link.clone(),
                expires_at: None,
            });
        }
        return;
    }
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.eval(format!(
            "window.dispatchEvent(new CustomEvent('dashbord-desktop:open-link', {{ detail: {} }}))",
            link
        ));
    }
}

/// Opens a navigation queued while the panel was not loaded yet (startup deep link, recent macOS notification).
pub fn flush_pending_route(app: &AppHandle, shared: &Shared) {
    let nav = shared.pending_nav.lock().ok().and_then(|mut p| p.take());
    if let Some(n) = nav {
        if let Some(exp) = n.expires_at {
            if std::time::Instant::now() > exp {
                return;
            }
        }
        open_link(app, shared, &n.link);
    }
}

/// Shows the main window on a panel route ("schedule", "notes/…"), using the panel's hash router.
pub fn open_route(app: &AppHandle, shared: &Shared, route: &str) {
    // "notes", "schedule/agenda", "settings/desktop" → the page's openLink, which also opens the
    // settings / connector panels that are not hash routes.
    let (module, tab) = route.split_once('/').unwrap_or((route, ""));
    let link = serde_json::json!({ "module": module, "tab": tab });
    open_link(app, shared, &link);
}

/// 按白名单打开独立工具窗。app 是桌面宿主，key 为托盘动作。无返回值，未就绪时显示主窗，创建异常写入日志。
/// 工具窗复用面板会话，不注入主窗桥接，不授予额外的原生命令权限。终端需用户在主机列表显式选择。
pub fn open_tool(app: &AppHandle, key: &str) {
    let (label, title, path) = match key {
        "tool-capture" => ("capture", "快速捕手", "/?capture=1"),
        "tool-terminal" => ("terminal", "终端 · 选择主机", "/#deploy/hosts"),
        "tool-notes" => ("notes", "笔记", "/#notes"),
        "tool-float" => ("market-float", "行情速览", "/?marketfloat=1#market-v2"),
        "tool-market" => ("market", "行情", "/#market-v2"),
        _ => return,
    };
    let shared = app.state::<Arc<Shared>>().inner().clone();
    // 处理从托盘或快捷键队列迟到的旧操作。连接器停用后不创建空白行情窗口。
    if matches!(key, "tool-market" | "tool-float")
        && !shared
            .market_ready
            .load(std::sync::atomic::Ordering::SeqCst)
    {
        return;
    }
    let Some(base) = shared.panel_origin() else {
        show_main(app);
        return;
    };
    let Ok(url) = Url::parse(&format!("{base}{path}")) else {
        return;
    };
    let app = app.clone();
    // 避免在 WebView 回调内同步创建新窗口。重复调用只聚焦，保留用户正在编辑的内容。
    std::thread::spawn(move || {
        if let Some(w) = app.get_webview_window(label) {
            let _ = w.unminimize();
            let _ = w.show();
            let _ = w.set_focus();
            return;
        }
        let capture = label == "capture";
        let opener = app.clone();
        let builder = WebviewWindowBuilder::new(&app, label, WebviewUrl::External(url))
            .title(title)
            .always_on_top(capture || label == "market-float")
            .disable_drag_drop_handler()
            .center()
            .on_navigation(move |url| origin(url) == base)
            .on_new_window(move |url, _| {
                route_new_window(&opener, &shared, url);
                NewWindowResponse::Deny
            });
        let builder = if label == "market-float" {
            // 输入独立窗口及标题，只有速览前缀可更新托盘提示；固定长度并过滤控制字符，不开放原生命令。
            builder
                .inner_size(370., 245.)
                .min_inner_size(300., 140.)
                .on_document_title_changed(|w, title| {
                    if let Some(value) = title.strip_prefix("行情速览 · ") {
                        let text: String =
                            value.chars().filter(|c| !c.is_control()).take(45).collect();
                        if let Some(tray) = w.app_handle().tray_by_id("main") {
                            let _ = tray.set_tooltip(Some(format!("Dashbord · {text}")));
                            #[cfg(target_os = "macos")]
                            let _ = tray.set_title(Some(text));
                        }
                    }
                })
        } else if capture {
            builder.inner_size(460., 350.).min_inner_size(340., 300.)
        } else {
            builder.inner_size(1180., 780.)
        };
        match builder.build() {
            Ok(w) if label == "market-float" => {
                // 输入原生窗口事件，销毁后移除菜单栏报价，避免关闭后残留上个用户的自选信息。
                w.on_window_event(move |event| {
                    if matches!(event, tauri::WindowEvent::Destroyed) {
                        if let Some(tray) = app.tray_by_id("main") {
                            let _ = tray.set_tooltip(Some("Dashbord"));
                            #[cfg(target_os = "macos")]
                            let _ = tray.set_title(None::<&str>);
                        }
                    }
                });
            }
            Ok(_) => {}
            Err(err) => eprintln!("[desktop] 创建{title}窗口失败：{err}"),
        }
    });
}
