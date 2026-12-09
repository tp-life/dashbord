//! Dashbord desktop shell (docs/plans/desktop-app.md). The Go backend stays the application; this
//! shell finds or starts it, shows its pages in a native window and adds tray / OS integration.

mod commands;
mod config;
mod sidecar;
mod state;
mod tray;
mod window;

use std::sync::atomic::Ordering;
use std::sync::{Arc, Mutex};

use tauri::{AppHandle, Manager, RunEvent, Url, WindowEvent};

use state::{Phase, Shared};

struct TrayState(Mutex<Option<tray::Tray>>);

/// Finds or starts the backend on a worker thread, then points the main window at it.
pub(crate) fn start_backend(app: AppHandle) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    if shared.starting.swap(true, Ordering::SeqCst) {
        return;
    }
    shared.set_phase(Phase::Starting);
    std::thread::spawn(move || {
        let result = sidecar::start();
        match result {
            Ok(b) => {
                let url = b.panel_url();
                eprintln!("[desktop] 后端就绪：{}（{:?}）", url, b.mode);
                shared.set_backend(b);
                shared.set_phase(Phase::Ready);
                if let Some(t) = app
                    .state::<TrayState>()
                    .0
                    .lock()
                    .ok()
                    .as_ref()
                    .and_then(|t| t.as_ref())
                {
                    t.refresh(&shared);
                }
                if let (Some(w), Ok(u)) = (app.get_webview_window(window::MAIN), Url::parse(&url)) {
                    let _ = w.navigate(u);
                }
            }
            Err(e) => {
                eprintln!("[desktop] {e}");
                shared.set_phase(Phase::Failed {
                    message: e.to_string(),
                    log: sidecar::log_path().display().to_string(),
                });
            }
        }
        shared.starting.store(false, Ordering::SeqCst);
    });
}

pub fn run() {
    let shared = Arc::new(Shared::default());
    let app = tauri::Builder::default()
        // Must be the first plugin: a second launch just brings the existing window forward.
        .plugin(tauri_plugin_single_instance::init(|app, _argv, _cwd| {
            window::show_main(app)
        }))
        .plugin(tauri_plugin_opener::init())
        .manage(shared.clone())
        .manage(TrayState(Mutex::new(None)))
        .invoke_handler(tauri::generate_handler![
            commands::splash_status,
            commands::splash_retry,
            commands::splash_open_log
        ])
        .setup(move |app| {
            let handle = app.handle().clone();
            let main = window::create_main(&handle, shared.clone())?;
            let close_shared = shared.clone();
            let main_for_events = main.clone();
            main.on_window_event(move |event| {
                // Closing hides: terminals, editors and plugin runtimes keep running (§6.2).
                if let WindowEvent::CloseRequested { api, .. } = event {
                    window::save_state(&main_for_events);
                    if !close_shared.is_quitting() {
                        api.prevent_close();
                        let _ = main_for_events.hide();
                    }
                }
            });
            match tray::create(&handle, shared.clone()) {
                Ok(t) => *app.state::<TrayState>().0.lock().unwrap() = Some(t),
                // Without a tray (no StatusNotifier host) the app still works; relaunching shows it.
                Err(e) => eprintln!("[desktop] 系统托盘不可用：{e}"),
            }
            start_backend(handle);
            Ok(())
        })
        .build(tauri::generate_context!())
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
        RunEvent::Reopen { .. } => window::show_main(app),
        _ => {}
    });
}
