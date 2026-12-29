//! Dashbord desktop shell (docs/plans/desktop-app.md). The Go backend stays the application; this
//! shell finds or starts it, shows its pages in a native window and adds tray / OS integration.

mod args;
mod commands;
mod config;
#[cfg(target_os = "linux")]
mod filedrop;
mod keychain;
mod shortcut;
mod sidecar;
mod sse;
mod state;
mod tray;
mod updates;
mod watchdog;
mod window;

use std::sync::atomic::Ordering;
use std::sync::{Arc, Mutex};

use tauri::{AppHandle, Manager, RunEvent, Url, WindowEvent};
use tauri_plugin_deep_link::DeepLinkExt;

use state::{Phase, Shared};

struct TrayState(Mutex<Option<tray::Tray>>);

pub(crate) fn refresh_tray(app: &AppHandle) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    if let Ok(t) = app.state::<TrayState>().0.lock() {
        if let Some(t) = t.as_ref() {
            t.refresh(&shared);
        }
    }
}

/// Finds or starts the backend on a worker thread, then points the main window at it.
pub(crate) fn start_backend(app: AppHandle) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    if shared.starting.swap(true, Ordering::SeqCst) {
        return;
    }
    shared.set_phase(Phase::Starting);
    std::thread::spawn(move || {
        let result = match config::load().key_storage {
            config::KeyStorage::File => sidecar::start(None).map_err(|e| e.to_string()),
            config::KeyStorage::Keychain => keychain::load()
                .map_err(|e| {
                    format!("主密钥保存在系统钥匙串中，但无法读取：{e}。解锁钥匙串后点「重试」")
                })
                .and_then(|key| sidecar::start(Some(&key)).map_err(|e| e.to_string())),
        };
        match result {
            // 等待启动时用户可能已退出。仅回收本次创建的子进程，附着模式不受影响。
            Ok(mut b) if shared.is_quitting() => b.stop(),
            Ok(b) => {
                let url = b.panel_url();
                eprintln!("[desktop] 后端就绪：{}（{:?}）", url, b.mode);
                shared.set_backend(b);
                shared.set_phase(Phase::Ready);
                refresh_tray(&app);
                if let (Some(w), Ok(u)) = (app.get_webview_window(window::MAIN), Url::parse(&url)) {
                    let _ = w.navigate(u);
                }
            }
            Err(e) => {
                eprintln!("[desktop] {e}");
                let log = sidecar::log_path().display().to_string();
                shared.set_phase(Phase::Failed {
                    message: e.clone(),
                    log: log.clone(),
                });
                // If the main window is already showing the panel page (e.g. takeover failed),
                // notify DesktopBridge so the error is surfaced instead of silently disappearing.
                if shared.bridge_ready.load(Ordering::SeqCst) {
                    if let Some(w) = app.get_webview_window(window::MAIN) {
                        let detail = serde_json::json!({ "message": e, "log": log });
                        let _ = w.eval(format!(
                            "window.dispatchEvent(new CustomEvent('dashbord-desktop:takeover-failed', {{ detail: {detail} }}))"
                        ));
                    }
                }
            }
        }
        shared.starting.store(false, Ordering::SeqCst);
    });
}

pub fn run() {
    let cfg = config::load();
    #[cfg(target_os = "linux")]
    if cfg.settings.webkit_disable_dmabuf
        && std::env::var_os("WEBKIT_DISABLE_DMABUF_RENDERER").is_none()
    {
        // Must happen before WebKitGTK initialises (plan §10.1).
        std::env::set_var("WEBKIT_DISABLE_DMABUF_RENDERER", "1");
    }
    let _ = cfg;

    let argv: Vec<String> = std::env::args().collect();
    let start_hidden = args::is_hidden(&argv);
    let first_actions = args::parse(&argv);

    let shared = Arc::new(Shared::default());
    let app = tauri::Builder::default()
        // Must be the first plugin: a second launch (CLI flags, deep links on Linux) is forwarded here.
        .plugin(tauri_plugin_single_instance::init(|app, argv, _cwd| {
            let actions = args::parse(&argv);
            if actions.is_empty() {
                window::show_main(app);
            } else {
                args::run(app, actions);
            }
        }))
        .plugin(tauri_plugin_deep_link::init())
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_autostart::init(
            tauri_plugin_autostart::MacosLauncher::LaunchAgent,
            Some(vec!["--hidden"]),
        ))
        .plugin(tauri_plugin_global_shortcut::Builder::new().build())
        .manage(shared.clone())
        .manage(TrayState(Mutex::new(None)))
        .invoke_handler(tauri::generate_handler![
            commands::splash_status,
            commands::splash_retry,
            commands::splash_open_log,
            commands::desktop_get_info,
            commands::desktop_bridge_ready,
            commands::desktop_read_drop,
            commands::desktop_pick_path,
            commands::desktop_open_external,
            commands::desktop_open_proxyd_console,
            commands::desktop_open_log,
            commands::desktop_get_settings,
            commands::desktop_save_settings,
            commands::desktop_set_auth_token,
            commands::desktop_takeover,
            commands::desktop_keychain_status,
            commands::desktop_keychain_migrate,
            commands::desktop_keychain_revert,
        ])
        .setup(move |app| {
            let handle = app.handle().clone();
            if let Some(key) = updates::PUBLIC_KEY.filter(|s| !s.trim().is_empty()) {
                handle.plugin(
                    tauri_plugin_updater::Builder::new()
                        .pubkey(key.trim())
                        .build(),
                )?;
            }
            let main = window::create_main(&handle, shared.clone())?;
            #[cfg(target_os = "linux")]
            filedrop::install(&main);
            if start_hidden {
                let _ = main.hide();
            }
            let close_shared = shared.clone();
            let main_for_events = main.clone();
            let close_app = handle.clone();
            let focus_shared = shared.clone();
            main.on_window_event(move |event| {
                if let WindowEvent::Focused(f) = event {
                    if std::env::var_os("DASHBORD_DESKTOP_DEBUG").is_some() {
                        eprintln!("[desktop] main focused={f}");
                    }
                    focus_shared.main_focused.store(*f, Ordering::SeqCst);
                }
                if let WindowEvent::CloseRequested { api, .. } = event {
                    window::save_state(&main_for_events);
                    if close_shared.is_quitting() {
                        return;
                    }
                    api.prevent_close();
                    if config::load().settings.close_to_tray {
                        // Terminals, editors and plugin runtimes keep running (§6.2).
                        window::hide_main(&close_app);
                    } else {
                        close_app.exit(0);
                    }
                }
            });

            match tray::create(&handle, shared.clone()) {
                Ok(t) => *app.state::<TrayState>().0.lock().unwrap() = Some(t),
                // Without a tray (no StatusNotifier host) the app still works; relaunching shows it.
                Err(e) => eprintln!("[desktop] 系统托盘不可用：{e}"),
            }

            // dashbord:// links: on macOS they arrive as events; on Linux through argv (above).
            let dl_app = handle.clone();
            app.deep_link().on_open_url(move |ev| {
                let actions: Vec<_> = ev
                    .urls()
                    .iter()
                    .filter_map(|u| args::parse_url(u.as_str()))
                    .collect();
                args::run(&dl_app, actions);
            });
            #[cfg(target_os = "linux")]
            if std::env::var_os("APPIMAGE").is_some() {
                // Packages register the scheme in their .desktop file; an AppImage has to do it itself.
                if let Err(e) = app.deep_link().register_all() {
                    eprintln!("[desktop] 注册 dashbord:// 失败：{e}");
                }
            }

            start_backend(handle.clone());
            watchdog::spawn(handle.clone());
            sse::spawn(handle.clone());
            updates::spawn(handle.clone());
            shortcut::apply(&handle);
            args::run(&handle, first_actions.clone());
            Ok(())
        })
        .build(desktop_context())
        .expect("build tauri app");

    app.run(|app, event| match event {
        RunEvent::ExitRequested { .. } => {
            let shared = app.state::<Arc<Shared>>();
            shared.quitting.store(true, Ordering::SeqCst);
            if let Some(w) = app.get_webview_window(window::MAIN) {
                window::save_state(&w);
            }
        }
        RunEvent::Exit => app.state::<Arc<Shared>>().stop_backend(),
        #[cfg(target_os = "macos")]
        RunEvent::Reopen { .. } => {
            window::show_main(app);
            let shared = app.state::<Arc<Shared>>().inner().clone();
            window::flush_pending_route(app, &shared);
        }
        _ => {}
    });
}

/// 无参数，返回桌面端编译期上下文。集中生成一次以免独立验收程序重复嵌入 macOS 属性清单，配置错误在编译时报告。
pub fn desktop_context() -> tauri::Context<tauri::Wry> {
    tauri::generate_context!()
}

/// 仅供独立原生验收程序使用，不向生产窗口公开调试入口。
#[cfg(all(target_os = "macos", debug_assertions))]
pub use tray::verify_market_window;
