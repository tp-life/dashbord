//! Shared desktop state.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Mutex, RwLock};
use std::time::Instant;

use serde::Serialize;

use crate::sidecar::{Backend, Mode};

/// Startup progress shown by the splash page (polled through `splash_status`).
#[derive(Debug, Clone, Serialize)]
#[serde(tag = "state", rename_all = "lowercase")]
pub enum Phase {
    Starting,
    Ready,
    Failed { message: String, log: String },
}

/// The Rust event subscriber's connection state (docs/plans/desktop-app.md §6.2).
#[derive(Debug, Clone, Default)]
pub struct EventsState {
    pub connected: bool,
    /// The backend asked for authentication (attached + panel password, no token yet).
    pub needs_auth: bool,
    /// Since when the stream has been down (None while connected or before the first attempt).
    pub down_since: Option<Instant>,
    /// Token minted by the page after sign-in (attached mode), see desktop_set_auth_token.
    pub page_token: Option<String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct UpdateInfo {
    pub version: String,
    pub url: String,
}

/// How the global shortcut is provided on this machine.
#[derive(Debug, Clone, Serialize, Default)]
pub struct ShortcutStatus {
    /// "global-shortcut" (macOS / X11), "portal" (Wayland xdg-desktop-portal), "off", "unavailable".
    pub backend: String,
    pub accelerator: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

/// A navigation queued while the panel is not loaded yet or waiting on macOS notification activation.
#[derive(Debug, Clone)]
pub struct PendingNav {
    pub link: serde_json::Value,
    pub expires_at: Option<Instant>,
}

pub struct Shared {
    pub backend: Mutex<Option<Backend>>,
    pub phase: Mutex<Phase>,
    pub starting: AtomicBool,
    pub quitting: AtomicBool,
    pub events: Mutex<EventsState>,
    pub update: Mutex<Option<UpdateInfo>>,
    pub shortcut: Mutex<ShortcutStatus>,
    /// A link to open once the panel is loaded or the window is next shown (deep link at startup,
    /// notification click on macOS).
    pub pending_nav: Mutex<Option<PendingNav>>,
    /// A key ring operation (migrate / revert) is running.
    pub busy: AtomicBool,
    /// Whether the main window has keyboard focus, from WindowEvent::Focused (the window's own
    /// is_focused() stays true after hiding on Wayland).
    pub main_focused: AtomicBool,
    /// The loaded page's DesktopBridge listens for our events; cleared whenever the main window
    /// starts loading a page, so routes are queued instead of dispatched into a loading page.
    pub bridge_ready: AtomicBool,
    /// 仅记录主窗口当前可挂载的外部页面，不参与权限判定、持久化、同步或备份。
    pub market_ready: AtomicBool,
    /// Files of the last native file drop, readable by the page once each (filedrop.rs).
    pub dropped: Mutex<Vec<std::path::PathBuf>>,
    origins: RwLock<(Option<String>, Option<String>)>,
}

impl Default for Shared {
    fn default() -> Self {
        Self {
            backend: Mutex::new(None),
            phase: Mutex::new(Phase::Starting),
            starting: AtomicBool::new(false),
            quitting: AtomicBool::new(false),
            events: Mutex::new(EventsState::default()),
            update: Mutex::new(None),
            shortcut: Mutex::new(ShortcutStatus::default()),
            pending_nav: Mutex::new(None),
            busy: AtomicBool::new(false),
            main_focused: AtomicBool::new(false),
            bridge_ready: AtomicBool::new(false),
            market_ready: AtomicBool::new(false),
            dropped: Mutex::new(Vec::new()),
            origins: RwLock::new((None, None)),
        }
    }
}

impl Shared {
    pub fn panel_origin(&self) -> Option<String> {
        self.origins.read().ok()?.0.clone()
    }

    pub fn console_origin(&self) -> Option<String> {
        self.origins.read().ok()?.1.clone()
    }

    pub fn set_backend(&self, b: Backend) {
        if let Ok(mut o) = self.origins.write() {
            *o = (
                Some(format!("http://{}", b.addr)),
                b.console_addr.as_ref().map(|c| format!("http://{c}")),
            );
        }
        if let Ok(mut ev) = self.events.lock() {
            *ev = EventsState::default();
        }
        if let Ok(mut slot) = self.backend.lock() {
            *slot = Some(b);
        }
    }

    pub fn set_phase(&self, p: Phase) {
        if let Ok(mut slot) = self.phase.lock() {
            *slot = p;
        }
    }

    pub fn mode(&self) -> Option<Mode> {
        self.backend.lock().ok()?.as_ref().map(|b| b.mode)
    }

    /// (addr, bearer token) for the event subscriber.
    pub fn events_endpoint(&self) -> Option<(String, Option<String>)> {
        let b = self.backend.lock().ok()?;
        let b = b.as_ref()?;
        let tok = b
            .events_token
            .clone()
            .or_else(|| self.events.lock().ok()?.page_token.clone());
        Some((b.addr.clone(), tok))
    }

    /// One-line description for the tray ("桌面端内置托管 · 127.0.0.1:9527 · v1.2.3").
    pub fn mode_label(&self) -> String {
        let Ok(guard) = self.backend.lock() else {
            return "后端未就绪".into();
        };
        match guard.as_ref() {
            Some(b) => {
                let m = match b.mode {
                    Mode::Managed => "桌面端内置托管",
                    Mode::Attached => "已附着本机常驻服务",
                };
                match &b.version {
                    Some(v) => format!("{m} · {} · {v}", b.addr),
                    None => format!("{m} · {}", b.addr),
                }
            }
            None => "后端未就绪".into(),
        }
    }

    pub fn is_quitting(&self) -> bool {
        self.quitting.load(Ordering::SeqCst)
    }

    /// 摘除意外退出的子进程，同时撤销旧面板地址。仅借用 self，返回是否需要恢复，锁异常时跳过。
    /// 与正常关闭共用后端互斥锁，防止主动退出被误判为崩溃。
    pub fn take_crashed_backend(&self) -> bool {
        let Ok(mut slot) = self.backend.lock() else {
            return false;
        };
        if !slot.as_mut().is_some_and(Backend::exited) {
            return false;
        }
        slot.take();
        if let Ok(mut origins) = self.origins.write() {
            *origins = (None, None);
        }
        self.bridge_ready.store(false, Ordering::SeqCst);
        true
    }

    /// Stops a managed backend (no-op when attached) and forgets it.
    pub fn stop_backend(&self) {
        if let Ok(mut slot) = self.backend.lock() {
            if let Some(b) = slot.as_mut() {
                b.stop();
            }
            *slot = None;
        }
    }
}
