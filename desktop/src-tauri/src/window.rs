//! The main window, the proxyd console window, link routing and downloads
//! (docs/plans/desktop-app.md §5.1, §6.1).

use std::path::{Path, PathBuf};
use std::sync::Arc;

use tauri::webview::{DownloadEvent, NewWindowResponse};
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
const INIT_SCRIPT: &str = r#"(function () {
  if (window.top !== window) return;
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
})();"#;

fn origin(u: &Url) -> String {
    u.origin().ascii_serialization()
}

pub fn create_main(app: &AppHandle, shared: Arc<Shared>) -> tauri::Result<WebviewWindow> {
    let saved = config::load().window;
    let nav_shared = shared.clone();
    let new_shared = shared.clone();
    let nav_app = app.clone();
    let new_app = app.clone();

    let mut b = WebviewWindowBuilder::new(app, MAIN, WebviewUrl::App("index.html".into()))
        .title("Dashbord")
        .min_inner_size(900.0, 600.0)
        .inner_size(1360.0, 860.0)
        // Leave file drops to the page (note images, collect uploads, imports).
        .disable_drag_drop_handler()
        .initialization_script(INIT_SCRIPT) // top frame only
        .on_navigation(move |url| allow_navigation(&nav_app, &nav_shared, url))
        .on_new_window(move |url, _features| {
            route_new_window(&new_app, &new_shared, url);
            NewWindowResponse::Deny
        })
        .on_download(handle_download);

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
            let dir = dirs::download_dir().unwrap_or_else(|| dirs::home_dir().unwrap_or_default());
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
}

pub fn toggle_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(MAIN) {
        if w.is_visible().unwrap_or(false) && w.is_focused().unwrap_or(false) {
            save_state(&w);
            let _ = w.hide();
        } else {
            show_main(app);
        }
    }
}

/// Shows the main window on a panel route ("schedule", "notes/…"), using the panel's hash router.
pub fn open_route(app: &AppHandle, shared: &Shared, route: &str) {
    show_main(app);
    if shared.panel_origin().is_none() {
        return;
    }
    if let Some(w) = app.get_webview_window(MAIN) {
        let _ = w.eval(format!(
            "location.hash = {}",
            serde_json::to_string(&format!("#{route}")).unwrap_or_default()
        ));
    }
}
