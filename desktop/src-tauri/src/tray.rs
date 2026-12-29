//! 系统托盘和行情速览窗口，菜单随外部行情连接器就绪状态变化。

use std::sync::Arc;

use tauri::menu::{
    CheckMenuItem, CheckMenuItemBuilder, Menu, MenuBuilder, MenuItem, MenuItemBuilder,
    PredefinedMenuItem, Submenu, SubmenuBuilder,
};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, Wry};
use tauri_plugin_autostart::ManagerExt as _;
use tauri_plugin_opener::OpenerExt;

use crate::state::Shared;
use crate::window;

pub struct Tray {
    menu: Menu<Wry>,
    market: Submenu<Wry>,
    mode_item: MenuItem<Wry>,
    update_item: MenuItem<Wry>,
    console_item: MenuItem<Wry>,
    autostart_item: CheckMenuItem<Wry>,
}

impl Tray {
    /// Refreshes the status lines and the launch-at-login check mark.
    pub fn refresh(&self, shared: &Shared) {
        // 主窗口尚未确认本机已安装并成功加载外部页面时，菜单中不留禁用占位项。
        let ready = shared
            .market_ready
            .load(std::sync::atomic::Ordering::SeqCst);
        let visible = self.menu.get("market-tools").is_some();
        if ready && !visible {
            let _ = self.menu.insert(&self.market, 4);
        } else if !ready && visible {
            let _ = self.menu.remove(&self.market);
        }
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
    let market = SubmenuBuilder::with_id(app, "market-tools", "行情")
        .text("tool-market", "独立行情窗口")
        .text("tool-float", "行情速览 · 显示或恢复鼠标")
        .text("float-pin", "切换速览置顶")
        .text("float-dim", "速览半透明")
        .text("float-clear", "速览不透明")
        .text("float-ignore", "开启速览穿透（从托盘恢复）")
        .text("float-close", "关闭速览")
        .build()?;
    let mut menu = MenuBuilder::new(app)
        .text("toggle", "显示 / 隐藏 Dashbord")
        .text("tool-capture", "快速捕手")
        .text("tool-terminal", "独立终端 · 选择主机")
        .text("tool-notes", "独立笔记窗口")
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
                "tool-float" | "float-pin" | "float-dim" | "float-clear" | "float-ignore"
                | "float-close" => market_window(app, id),
                "browser" => {
                    if let Some(o) = menu_shared.panel_origin() {
                        let _ = app.opener().open_url(format!("{o}/"), None::<&str>);
                    }
                }
                "quit" => quit(app),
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
        menu,
        market,
        mode_item,
        update_item,
        console_item,
        autostart_item,
    })
}

/// 输入桌面宿主 app 与白名单操作 id，仅改变独立速览窗口，无返回值。窗口缺失时只响应显式打开。
/// 穿透必须有可用托盘，恢复项先关闭穿透再聚焦；即使快捷键冲突也能从菜单退出。
pub fn market_window(app: &AppHandle, id: &str) {
    let Some(w) = app.get_webview_window("market-float") else {
        if id == "tool-float" {
            window::open_tool(app, id);
        }
        return;
    };
    match id {
        "tool-float" => {
            let _ = w.set_ignore_cursor_events(false);
            let _ = w.unminimize();
            let _ = w.show();
            let _ = w.set_focus();
        }
        "float-ignore" if app.tray_by_id("main").is_some() => {
            let _ = w.set_ignore_cursor_events(true);
        }
        "float-pin" => {
            if let Ok(pinned) = w.is_always_on_top() {
                let _ = w.set_always_on_top(!pinned);
            }
        }
        "float-close" => {
            let _ = w.close();
        }
        "float-dim" | "float-clear" => {
            #[cfg(target_os = "macos")]
            {
                let alpha = if id == "float-dim" { 0.65 } else { 1.0 };
                let win = w.clone();
                // 原生窗口指针只在主线程获取和使用，不跨线程保存，已经释放的窗口跳过。
                let _ = w.run_on_main_thread(move || {
                    if let Ok(ptr) = win.ns_window() {
                        // 安全性由 Tauri 对存活窗口返回的 NSWindow 指针与主线程约束保证。
                        unsafe {
                            (&*ptr.cast::<objc2_app_kit::NSWindow>()).setAlphaValue(alpha);
                        }
                    }
                });
            }
            #[cfg(target_os = "windows")]
            if let Ok(handle) = w.hwnd() {
                // 仅使用 Tauri 提供的当前进程窗口句柄，保留其他扩展样式。系统拒绝时保持原透明度。
                #[link(name = "user32")]
                extern "system" {
                    fn GetWindowLongW(hwnd: *mut std::ffi::c_void, index: i32) -> i32;
                    fn SetWindowLongW(hwnd: *mut std::ffi::c_void, index: i32, value: i32) -> i32;
                    fn SetLayeredWindowAttributes(
                        hwnd: *mut std::ffi::c_void,
                        key: u32,
                        alpha: u8,
                        flags: u32,
                    ) -> i32;
                }
                unsafe {
                    let h = handle.0 as *mut std::ffi::c_void;
                    SetWindowLongW(h, -20, GetWindowLongW(h, -20) | 0x80000);
                    SetLayeredWindowAttributes(h, 0, if id == "float-dim" { 165 } else { 255 }, 2);
                }
            }
        }
        _ => {}
    }
}

/// 输入当前应用句柄，无返回值。统一走 Tauri 退出流程，由宿主退出事件负责停止其拥有的服务。
fn quit(app: &AppHandle) {
    app.exit(0);
}

/// 输入独立测试进程的桌面应用，返回窗口或菜单初始化错误。必须运行在主线程，属性不符时中止验收。
#[cfg(all(target_os = "macos", debug_assertions))]
pub fn verify_market_window(app: &mut tauri::App) -> Result<(), Box<dyn std::error::Error>> {
    use std::sync::atomic::Ordering;
    let handle = app.handle().clone();
    let shared = Arc::new(Shared::default());
    let tray = create(&handle, shared.clone())?;
    assert!(tray.menu.get("market-tools").is_none());
    shared.market_ready.store(true, Ordering::SeqCst);
    tray.refresh(&shared);
    assert!(
        tray.market.get("float-ignore").is_some()
            && tray.menu.get("market-tools").is_some()
            && tray.menu.get("quit").is_some()
    );
    let w = tauri::WebviewWindowBuilder::new(
        app,
        "market-float",
        tauri::WebviewUrl::External("about:blank".parse()?),
    )
    .title("行情速览验收")
    .inner_size(310., 120.)
    .focused(false)
    .build()?;
    // 在事件循环启动后从主线程逐项读取真实 NSWindow 属性，避免仅凭 Tauri 返回值判定成功。
    std::thread::spawn(move || {
        std::thread::sleep(std::time::Duration::from_millis(350));
        let h = handle.clone();
        // 无参主线程回调，无返回值。窗口存活期间使用借用指针，关闭后不再访问原生对象。
        handle
            .run_on_main_thread(move || {
                let raw = w.ns_window().expect("获取原生窗口");
                // 安全性由主线程、当前窗口强引用和关闭前的同步检查保证。
                let ns = unsafe { &*raw.cast::<objc2_app_kit::NSWindow>() };
                let pinned = w.is_always_on_top().unwrap();
                market_window(&h, "float-pin");
                assert_ne!(w.is_always_on_top().unwrap(), pinned);
                market_window(&h, "float-dim");
                assert!((ns.alphaValue() - 0.65).abs() < 0.01);
                market_window(&h, "float-clear");
                assert_eq!(ns.alphaValue(), 1.0);
                market_window(&h, "float-ignore");
                assert!(ns.ignoresMouseEvents());
                market_window(&h, "tool-float");
                assert!(!ns.ignoresMouseEvents());
                shared.market_ready.store(false, Ordering::SeqCst);
                tray.refresh(&shared);
                assert!(tray.menu.get("market-tools").is_none());
                market_window(&h, "float-close");
                eprintln!("菜单注册与卸载、置顶、透明度、穿透及恢复通过，执行托盘退出");
                quit(&h);
            })
            .expect("主线程不可用");
    });
    Ok(())
}
