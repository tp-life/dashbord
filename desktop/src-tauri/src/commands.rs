//! IPC commands. Phase 1 only serves the bundled splash page: the capability in
//! capabilities/splash.json grants them to local (bundled) content, never to the panel's
//! http://127.0.0.1 origin, where frontend plugins and connector pages also run (plan §5.2).

use std::sync::Arc;

use tauri::{AppHandle, State};
use tauri_plugin_opener::OpenerExt;

use crate::sidecar;
use crate::state::{Phase, Shared};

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
