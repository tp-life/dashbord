//! Machine-local desktop preferences in `<data_dir>/desktop.json`.
//!
//! Sync ownership (AGENTS.md §1.1): **option 3 — excluded from sync and from dashbord.db**. Everything
//! here is bound to this machine:
//! - window size / position / maximized state: depends on this machine's displays and layout;
//! - the managed backend's fixed ports (`managed_addr`, `managed_console_addr`): local port
//!   occupancy. They stay fixed because localStorage / IndexedDB / Service Worker are keyed by origin
//!   including the port, so a changing port would silently reset the panel's per-browser state;
//! - close-to-tray, launch at login (the OS login item itself), global shortcut: local desktop
//!   environment; shortcut syntax differs between macOS and Linux WMs;
//! - notification switches: per-device interruption policy;
//! - master key storage mode (`file` / `keychain`): bound to this machine's key ring, and the
//!   master key must never leave the machine (likewise the `master.key.keychain` marker next to
//!   the data, and the in-memory events-stream tokens, which are never persisted);
//! - download folder and the WebKitGTK DMA-BUF workaround: local paths and local GPU/driver quirks;
//! - update checks: per-install choice.

use std::fs;
use std::io::Write;
use std::path::PathBuf;

use serde::{Deserialize, Serialize};

pub const DEFAULT_SHORTCUT: &str = "CmdOrCtrl+Shift+Space";

#[derive(Debug, Clone, Serialize, Deserialize)]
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
    /// Where the master key lives (docs/plans/desktop-app.md §7).
    pub key_storage: KeyStorage,
    #[serde(flatten)]
    pub settings: Settings,
}

impl Default for DesktopConfig {
    fn default() -> Self {
        Self {
            managed_addr: None,
            managed_console_addr: None,
            window: None,
            key_storage: KeyStorage::File,
            settings: Settings::default(),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum KeyStorage {
    File,
    Keychain,
}

/// The preferences the 「设置 › 桌面端」 page edits.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct Settings {
    /// Closing the main window hides it to the tray (otherwise it quits).
    pub close_to_tray: bool,
    pub notifications: NotifyPrefs,
    pub shortcut_enabled: bool,
    pub shortcut: String,
    pub check_updates: bool,
    /// Download folder; empty means the system Downloads folder.
    pub download_dir: String,
    /// Linux: set WEBKIT_DISABLE_DMABUF_RENDERER=1 (blank or flickering windows on some GPUs).
    pub webkit_disable_dmabuf: bool,
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            close_to_tray: true,
            notifications: NotifyPrefs::default(),
            shortcut_enabled: true,
            shortcut: DEFAULT_SHORTCUT.into(),
            check_updates: true,
            download_dir: String::new(),
            webkit_disable_dmabuf: false,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct NotifyPrefs {
    pub enabled: bool,
    /// Schedule / todo reminders and market price alerts.
    pub reminders: bool,
    /// Failed tasks and error-level alerts.
    pub errors: bool,
    /// Notifications raised by frontend plugins.
    pub plugins: bool,
    /// Skip the system popup while the main window is focused (the page shows a toast).
    pub skip_when_focused: bool,
}

impl Default for NotifyPrefs {
    fn default() -> Self {
        Self {
            enabled: true,
            reminders: true,
            errors: true,
            plugins: true,
            skip_when_focused: true,
        }
    }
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

/// The download folder: the configured one, else the system Downloads folder.
pub fn download_dir() -> PathBuf {
    let s = load().settings.download_dir;
    if !s.trim().is_empty() {
        return expand_home(s.trim());
    }
    dirs::download_dir().unwrap_or_else(|| dirs::home_dir().unwrap_or_default())
}

pub fn expand_home(p: &str) -> PathBuf {
    match p.strip_prefix("~/") {
        Some(rest) => dirs::home_dir().unwrap_or_default().join(rest),
        None => PathBuf::from(p),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn old_files_get_defaults() {
        let c: DesktopConfig = serde_json::from_str(r#"{"managed_addr":"127.0.0.1:1"}"#).unwrap();
        assert_eq!(c.managed_addr.as_deref(), Some("127.0.0.1:1"));
        assert_eq!(c.key_storage, KeyStorage::File);
        assert!(c.settings.close_to_tray && c.settings.notifications.reminders);
        assert_eq!(c.settings.shortcut, DEFAULT_SHORTCUT);
    }
}
