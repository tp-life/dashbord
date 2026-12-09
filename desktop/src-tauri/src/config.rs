//! Machine-local desktop preferences in `<data_dir>/desktop.json`.
//!
//! Sync ownership (AGENTS.md §1.1): **option 3 — excluded from sync and from dashbord.db**. Everything
//! here is bound to this machine:
//! - window size / position / maximized state: depends on this machine's displays and layout;
//! - the managed backend's fixed ports (`managed_addr`, `managed_console_addr`): local port
//!   occupancy. They stay fixed because localStorage / IndexedDB / Service Worker are keyed by origin
//!   including the port, so a changing port would silently reset the panel's per-browser state;
//! - (Phase 2) tray behaviour, launch-at-login, global shortcut, notification filters, master key
//!   storage mode and download folder: local desktop environment, key ring availability and
//!   per-device interruption policy. The master key in particular must never leave the machine.

use std::fs;
use std::io::Write;
use std::path::PathBuf;

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DesktopConfig {
    /// Listen address of the desktop-managed backend, reused on every launch (see module docs).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub managed_addr: Option<String>,
    /// Listen address of the managed backend's proxyd console proxy.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub managed_console_addr: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub window: Option<WindowState>,
}

/// Main window geometry in logical pixels.
#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
pub struct WindowState {
    pub width: f64,
    pub height: f64,
    pub x: f64,
    pub y: f64,
    #[serde(default)]
    pub maximized: bool,
}

/// The Dashbord data directory: `DASHBORD_DATA_DIR`, else `~/.dashbord` (same rule as the Go
/// backend's internal/config).
pub fn data_dir() -> PathBuf {
    if let Some(v) = std::env::var_os("DASHBORD_DATA_DIR").filter(|v| !v.is_empty()) {
        return PathBuf::from(v);
    }
    dirs::home_dir()
        .unwrap_or_else(|| PathBuf::from("."))
        .join(".dashbord")
}

fn path() -> PathBuf {
    data_dir().join("desktop.json")
}

pub fn load() -> DesktopConfig {
    fs::read(path())
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .unwrap_or_default()
}

/// Atomically rewrites desktop.json (0600).
pub fn save(cfg: &DesktopConfig) -> std::io::Result<()> {
    let dir = data_dir();
    fs::create_dir_all(&dir)?;
    let tmp = dir.join(".desktop.json.tmp");
    {
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create(true).truncate(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        let mut f = opts.open(&tmp)?;
        f.write_all(&serde_json::to_vec_pretty(cfg)?)?;
        f.sync_all()?;
    }
    fs::rename(tmp, path())
}

/// Loads, applies `f` and saves.
pub fn update(f: impl FnOnce(&mut DesktopConfig)) {
    let mut cfg = load();
    f(&mut cfg);
    if let Err(e) = save(&cfg) {
        eprintln!("[desktop] save desktop.json: {e}");
    }
}
