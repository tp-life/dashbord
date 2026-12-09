//! Shared desktop state.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Mutex, RwLock};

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

pub struct Shared {
    pub backend: Mutex<Option<Backend>>,
    pub phase: Mutex<Phase>,
    pub starting: AtomicBool,
    pub quitting: AtomicBool,
    origins: RwLock<(Option<String>, Option<String>)>,
}

impl Default for Shared {
    fn default() -> Self {
        Self {
            backend: Mutex::new(None),
            phase: Mutex::new(Phase::Starting),
            starting: AtomicBool::new(false),
            quitting: AtomicBool::new(false),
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
        if let Ok(mut slot) = self.backend.lock() {
            *slot = Some(b);
        }
    }

    pub fn set_phase(&self, p: Phase) {
        if let Ok(mut slot) = self.phase.lock() {
            *slot = p;
        }
    }

    /// One-line description for the tray ("内置托管 · 127.0.0.1:9527").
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

    /// Stops a managed backend (no-op when attached).
    pub fn stop_backend(&self) {
        if let Ok(mut slot) = self.backend.lock() {
            if let Some(b) = slot.as_mut() {
                b.stop();
            }
        }
    }
}
