//! Global shortcut (docs/plans/desktop-app.md §6.3): show/hide the main window (with a separate
//! portal/CLI action for opening the command palette directly).
//!
//! macOS and X11 register the accelerator directly. Wayland forbids global key grabs, so there the
//! shell asks xdg-desktop-portal's GlobalShortcuts interface (KDE, GNOME 48+, Hyprland…) and, where
//! that is missing, relies on the single-instance CLI (`dashbord-desktop --toggle` / `--command`)
//! that 「设置 › 桌面端」 shows ready-made WM bindings for.

use std::sync::Arc;

use tauri::{AppHandle, Manager};

use crate::config;
use crate::state::{Shared, ShortcutStatus};
use crate::window;

/// What a shortcut press does: hide if focused, else show and focus the main window.
pub fn trigger(app: &AppHandle) {
    window::toggle_main(app);
}

pub fn is_wayland() -> bool {
    cfg!(target_os = "linux")
        && std::env::var_os("WAYLAND_DISPLAY").is_some()
        && std::env::var("GDK_BACKEND")
            .map(|v| !v.starts_with("x11"))
            .unwrap_or(true)
}

/// (Re)applies the shortcut setting. Called at startup and after the settings change.
pub fn apply(app: &AppHandle) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    let s = config::load().settings;
    let accel = s.shortcut.trim().to_string();
    let set = |st: ShortcutStatus| {
        eprintln!(
            "[desktop] 全局快捷键：{} {} {}",
            st.backend,
            st.accelerator,
            st.error.as_deref().unwrap_or("")
        );
        if let Ok(mut slot) = shared.shortcut.lock() {
            *slot = st;
        }
    };
    if !s.shortcut_enabled || accel.is_empty() {
        unregister(app);
        set(ShortcutStatus {
            backend: "off".into(),
            accelerator: accel,
            error: None,
        });
        return;
    }
    if is_wayland() {
        #[cfg(target_os = "linux")]
        portal::bind(app.clone(), accel);
        return;
    }
    use tauri_plugin_global_shortcut::{GlobalShortcutExt, ShortcutState};
    unregister(app);
    let res = app
        .global_shortcut()
        .on_shortcut(accel.as_str(), |app, _sc, ev| {
            if ev.state == ShortcutState::Pressed {
                trigger(app);
            }
        });
    // 主窗口的用户自定义组合键优先，捕手快捷键冲突时仍可通过托盘打开。
    if let Err(e) = app
        .global_shortcut()
        .on_shortcut("CmdOrCtrl+Shift+I", |app, _, ev| {
            if ev.state == ShortcutState::Pressed {
                crate::window::open_tool(app, "tool-capture");
            }
        })
    {
        eprintln!("[desktop] 快速捕手快捷键不可用：{e}");
    }
    // 本机未安装或已停用时不占用系统组合键。重新装配前已统一注销旧快捷键。
    if shared
        .market_ready
        .load(std::sync::atomic::Ordering::SeqCst)
    {
        // 速览快捷键按下时优先恢复穿透，注册冲突仍保留托盘入口；回调不返回结果。
        if let Err(e) = app
            .global_shortcut()
            .on_shortcut("CmdOrCtrl+Shift+M", |app, _, ev| {
                if ev.state == ShortcutState::Pressed {
                    crate::tray::market_window(app, "tool-float");
                }
            })
        {
            eprintln!("[desktop] 行情速览快捷键不可用：{e}");
        }
    }
    set(match res {
        Ok(()) => ShortcutStatus {
            backend: "global-shortcut".into(),
            accelerator: accel,
            error: None,
        },
        Err(e) => ShortcutStatus {
            backend: "unavailable".into(),
            accelerator: accel,
            error: Some(format!(
                "注册快捷键失败（可能已被其他程序占用或格式无效）：{e}"
            )),
        },
    });
}

fn unregister(app: &AppHandle) {
    use tauri_plugin_global_shortcut::GlobalShortcutExt;
    if !is_wayland() {
        let _ = app.global_shortcut().unregister_all();
    }
}

/// 将快捷键字符串 accel 转为门户建议格式，返回转换后的字符串，无法识别的按键保持原样。
#[cfg(any(target_os = "linux", test))]
pub fn to_xdg_trigger(accel: &str) -> String {
    accel
        .split('+')
        .map(|p| match p.trim().to_ascii_lowercase().as_str() {
            "cmdorctrl" | "commandorcontrol" | "ctrl" | "control" => "CTRL".to_string(),
            "shift" => "SHIFT".to_string(),
            "alt" | "option" => "ALT".to_string(),
            "super" | "cmd" | "command" | "meta" => "LOGO".to_string(),
            key => key.to_string(),
        })
        .collect::<Vec<_>>()
        .join("+")
}

#[cfg(target_os = "linux")]
mod portal {
    use std::sync::Arc;

    use ashpd::desktop::global_shortcuts::{GlobalShortcuts, NewShortcut};
    use futures_util::StreamExt;
    use tauri::{AppHandle, Manager};

    use crate::state::{Shared, ShortcutStatus};

    pub const APP_ID: &str = "com.dashbord.desktop";

    /// The portal resolves the app id through a desktop entry. Packages install
    /// /usr/share/applications/com.dashbord.desktop.desktop (NoDisplay); development builds and
    /// AppImages get one written to ~/.local/share/applications here when none is found.
    fn ensure_desktop_entry() {
        let name = format!("{APP_ID}.desktop");
        let mut dirs: Vec<std::path::PathBuf> = Vec::new();
        if let Some(d) = dirs::data_dir() {
            dirs.push(d);
        }
        let sys =
            std::env::var("XDG_DATA_DIRS").unwrap_or_else(|_| "/usr/local/share:/usr/share".into());
        dirs.extend(
            sys.split(':')
                .filter(|s| !s.is_empty())
                .map(std::path::PathBuf::from),
        );
        if dirs
            .iter()
            .any(|d| d.join("applications").join(&name).exists())
        {
            return;
        }
        let Some(user) = dirs::data_dir() else { return };
        let exe = std::env::var_os("APPIMAGE")
            .map(std::path::PathBuf::from)
            .or_else(|| std::env::current_exe().ok())
            .unwrap_or_default();
        let entry = format!(
            "[Desktop Entry]\nType=Application\nName=Dashbord\nExec=\"{}\" %u\nIcon=dashbord-desktop\nNoDisplay=true\n",
            exe.display()
        );
        let dir = user.join("applications");
        if std::fs::create_dir_all(&dir).is_ok() {
            if let Err(e) = std::fs::write(dir.join(&name), entry) {
                eprintln!("[desktop] 写入 {name} 失败：{e}");
            }
        }
    }

    static STARTED: std::sync::atomic::AtomicBool = std::sync::atomic::AtomicBool::new(false);

    /// Binds "toggle" and "command" through the portal. The compositor owns the actual keys (the
    /// user confirms or changes them in its dialog / config); our accelerator is only a hint, so a
    /// running session is not rebound when the setting changes.
    pub fn bind(app: AppHandle, accel: String) {
        let shared = app.state::<Arc<Shared>>().inner().clone();
        if STARTED.swap(true, std::sync::atomic::Ordering::SeqCst) {
            if let Ok(mut s) = shared.shortcut.lock() {
                s.accelerator = accel;
            }
            return;
        }
        tauri::async_runtime::spawn(async move {
            let set = |st: ShortcutStatus| {
                eprintln!(
                    "[desktop] 全局快捷键：{} {} {}",
                    st.backend,
                    st.accelerator,
                    st.error.as_deref().unwrap_or("")
                );
                if let Ok(mut slot) = shared.shortcut.lock() {
                    *slot = st;
                }
            };
            let result: Result<(), String> = async {
                ensure_desktop_entry();
                // Host (non-sandboxed) apps must claim an app id before using portals.
                let app_id: ashpd::AppID = "com.dashbord.desktop"
                    .parse()
                    .map_err(|e: ashpd::Error| e.to_string())?;
                if let Err(e) = ashpd::register_host_app(app_id).await {
                    eprintln!("[desktop] portal 注册 app id 失败（继续尝试）：{e}");
                }
                let gs = GlobalShortcuts::new().await.map_err(|e| e.to_string())?;
                let session = gs.create_session().await.map_err(|e| e.to_string())?;
                let hint = super::to_xdg_trigger(&accel);
                let shortcuts = [
                    NewShortcut::new("toggle", "显示 / 隐藏 Dashbord")
                        .preferred_trigger(hint.as_str()),
                    NewShortcut::new("capture", "快速捕手").preferred_trigger("CTRL+SHIFT+i"),
                    NewShortcut::new("command", "打开 Dashbord 命令面板"),
                ];
                gs.bind_shortcuts(&session, &shortcuts, None)
                    .await
                    .map_err(|e| e.to_string())?
                    .response()
                    .map_err(|e| e.to_string())?;
                set(ShortcutStatus {
                    backend: "portal".into(),
                    accelerator: accel.clone(),
                    error: None,
                });
                let mut activated = gs.receive_activated().await.map_err(|e| e.to_string())?;
                while let Some(ev) = activated.next().await {
                    let app = app.clone();
                    match ev.shortcut_id() {
                        "toggle" => super::trigger(&app),
                        "capture" => crate::window::open_tool(&app, "tool-capture"),
                        "command" => crate::window::open_palette(&app),
                        _ => {}
                    }
                }
                drop(session);
                Ok(())
            }
            .await;
            if let Err(e) = result {
                STARTED.store(false, std::sync::atomic::Ordering::SeqCst);
                set(ShortcutStatus {
                    backend: "unavailable".into(),
                    accelerator: accel,
                    error: Some(format!(
                        "Wayland 下无法通过 xdg-desktop-portal 注册全局快捷键（{e}）。请在窗口管理器中把快捷键绑定到 `dashbord-desktop --toggle`"
                    )),
                });
            }
        });
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn xdg_trigger() {
        assert_eq!(
            super::to_xdg_trigger("CmdOrCtrl+Shift+Space"),
            "CTRL+SHIFT+space"
        );
        assert_eq!(super::to_xdg_trigger("Super+Alt+D"), "LOGO+ALT+d");
    }
}
