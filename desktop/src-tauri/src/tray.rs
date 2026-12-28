//! System tray (docs/plans/desktop-app.md §6.2).

use std::sync::Arc;

use tauri::menu::{
    CheckMenuItem, CheckMenuItemBuilder, MenuBuilder, MenuItem, MenuItemBuilder, PredefinedMenuItem,
};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Wry};
use tauri_plugin_autostart::ManagerExt as _;
use tauri_plugin_opener::OpenerExt;

use crate::state::Shared;
use crate::window;

pub struct Tray {
    mode_item: MenuItem<Wry>,
    update_item: MenuItem<Wry>,
    console_item: MenuItem<Wry>,
    autostart_item: CheckMenuItem<Wry>,
}

impl Tray {
    /// Refreshes the status lines and the launch-at-login check mark.
    pub fn refresh(&self, shared: &Shared) {
        let _ = self.mode_item.set_text(shared.mode_label());
        match shared.update.lock().ok().and_then(|u| u.clone()) {
            Some(u) => {
                let _ = self
                    .update_item
                    .set_text(format!("发现新版本 v{}，前往下载…", u.version));
                let _ = self.update_item.set_enabled(true);
            }
            None => {
                let _ = self.update_item.set_text("已是最新版本");
                let _ = self.update_item.set_enabled(false);
            }
        }
        let _ = self
            .console_item
            .set_enabled(shared.console_origin().is_some());
        let _ = self.autostart_item.set_checked(
            self.autostart_item
                .app_handle()
                .autolaunch()
                .is_enabled()
                .unwrap_or(false),
        );
    }
}

const ROUTES: [(&str, &str, &str); 4] = [
    ("route:home", "工作台", "home"),
    ("route:schedule", "日程", "schedule"),
    ("route:notes", "笔记", "notes"),
    ("route:projects", "项目", "projects"),
];

pub fn create(app: &AppHandle, shared: Arc<Shared>) -> tauri::Result<Tray> {
    let mode_item = MenuItemBuilder::with_id("mode", shared.mode_label())
        .enabled(false)
        .build(app)?;
    let update_item = MenuItemBuilder::with_id("update", "已是最新版本")
        .enabled(false)
        .build(app)?;
    // The full proxyd console (single-sign-on proxy on the sibling port), in its own window.
    let console_item = MenuItemBuilder::with_id("console", "proxyd 完整控制台")
        .enabled(shared.console_origin().is_some())
        .build(app)?;
    let autostart_item = CheckMenuItemBuilder::with_id("autostart", "登录时启动（静默到托盘）")
        .checked(app.autolaunch().is_enabled().unwrap_or(false))
        .build(app)?;
    let mut menu = MenuBuilder::new(app)
        .text("toggle", "显示 / 隐藏 Dashbord")
        .text("tool-capture", "快速捕手")
        .text("tool-terminal", "独立终端 · 选择主机")
        .text("tool-notes", "独立笔记窗口")
        .text("tool-market", "独立行情窗口")
        .separator();
    for (id, label, _) in ROUTES {
        menu = menu.text(id, label);
    }
    let menu = menu
        .item(&PredefinedMenuItem::separator(app)?)
        .item(&mode_item)
        .item(&update_item)
        .item(&console_item)
        .text("browser", "在浏览器中打开面板")
        .item(&autostart_item)
        .separator()
        .text("quit", "退出 Dashbord")
        .build()?;

    let icon = app.default_window_icon().cloned();
    let menu_shared = shared.clone();
    let mut tray = TrayIconBuilder::with_id("main")
        .tooltip("Dashbord")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(move |app, event| {
            let id = event.id().as_ref();
            match id {
                "toggle" => window::toggle_main(app),
                "tool-capture" | "tool-notes" | "tool-market" | "tool-terminal" => {
                    window::open_tool(app, id)
                }
                "browser" => {
                    if let Some(o) = menu_shared.panel_origin() {
                        let _ = app.opener().open_url(format!("{o}/"), None::<&str>);
                    }
                }
                "quit" => app.exit(0),
                "console" => {
                    if let Some(u) = menu_shared
                        .console_origin()
                        .and_then(|o| url::Url::parse(&format!("{o}/")).ok())
                    {
                        window::open_console(app, u);
                    }
                }
                "update" => {
                    if let Some(u) = menu_shared.update.lock().ok().and_then(|u| u.clone()) {
                        if crate::updates::PUBLIC_KEY.is_some_and(|s| !s.trim().is_empty()) {
                            crate::updates::install(app.clone(), u.version);
                        } else {
                            let _ = app.opener().open_url(u.url, None::<&str>);
                        }
                    }
                }
                "autostart" => {
                    let al = app.autolaunch();
                    let on = al.is_enabled().unwrap_or(false);
                    let r = if on { al.disable() } else { al.enable() };
                    if let Err(e) = r {
                        eprintln!("[desktop] 开机启动设置失败：{e}");
                    }
                    crate::refresh_tray(app);
                }
                _ => {
                    if let Some((_, _, route)) = ROUTES.iter().find(|(rid, _, _)| *rid == id) {
                        window::open_route(app, &menu_shared, route);
                    }
                }
            }
        })
        // Left click toggles the window where the platform reports clicks (not on Linux AppIndicator).
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                window::toggle_main(tray.app_handle());
            }
        });
    if let Some(icon) = icon {
        tray = tray.icon(icon);
    }
    tray.build(app)?;
    Ok(Tray {
        mode_item,
        update_item,
        console_item,
        autostart_item,
    })
}
