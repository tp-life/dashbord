//! Linux file drops from other apps (file manager → note images, collect uploads, imports).
//!
//! WebKitGTK 2.52+ hands the page an empty `dataTransfer.files` for drops from other apps
//! (WebKit bug 323277: `DataTransfer::allowsFileAccess()` is false on every non-Cocoa port). We
//! intercept only drops whose data is a list of existing local files, keep the paths in the shell,
//! and tell the page (`dashbord-desktop:file-drop`); DesktopBridge reads each file through
//! `desktop_read_drop` and dispatches a synthetic drop carrying real `File`s at the same point.
//! Any other drop (text, links, in-page drags such as reordering) stays with WebKit.

use std::cell::RefCell;
use std::path::PathBuf;
use std::rc::Rc;
use std::sync::Arc;

use gtk::gdk::DragContext;
use gtk::prelude::*;
use tauri::{AppHandle, Manager, WebviewWindow};

use crate::state::Shared;

/// The drag whose data turned out to be local files, with those files.
type Pending = Rc<RefCell<Option<(DragContext, Vec<PathBuf>)>>>;

pub fn install(win: &WebviewWindow) {
    let app = win.app_handle().clone();
    let _ = win.with_webview(move |wv| {
        let view: webkit2gtk::WebView = wv.inner();
        let pending: Pending = Rc::default();
        {
            let pending = pending.clone();
            view.connect_drag_data_received(move |_, ctx, _, _, data, _, _| {
                let uris = data.uris();
                if uris.is_empty() {
                    return; // another target of the same drag (text/html, text/plain…)
                }
                let paths: Vec<PathBuf> = uris.iter().filter_map(|u| local_file(u)).collect();
                if std::env::var_os("DASHBORD_DESKTOP_DEBUG").is_some() {
                    eprintln!(
                        "[desktop] drag data: {} uri(s), {} local file(s)",
                        uris.len(),
                        paths.len()
                    );
                }
                *pending.borrow_mut() = (paths.len() == uris.len()).then(|| (ctx.clone(), paths));
            });
        }
        view.connect_drag_drop(move |_, ctx, x, y, time| {
            let taken = pending.borrow_mut().take();
            if std::env::var_os("DASHBORD_DESKTOP_DEBUG").is_some() {
                eprintln!(
                    "[desktop] drag drop at {x},{y}: pending={} same_ctx={}",
                    taken.is_some(),
                    taken.as_ref().is_some_and(|(c, _)| c == ctx)
                );
            }
            let Some((c, paths)) = taken.filter(|(c, _)| c == ctx) else {
                return false;
            };
            drop(c);
            ctx.drop_finish(true, time);
            deliver(&app, paths, x, y);
            true
        });
    });
}

fn local_file(uri: &str) -> Option<PathBuf> {
    let (path, _) = gtk::glib::filename_from_uri(uri).ok()?;
    path.is_file().then_some(path)
}

fn deliver(app: &AppHandle, paths: Vec<PathBuf>, x: i32, y: i32) {
    let files: Vec<_> = paths
        .iter()
        .map(|p| {
            let meta = std::fs::metadata(p).ok();
            serde_json::json!({
                "name": p.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default(),
                "size": meta.as_ref().map(|m| m.len()).unwrap_or(0),
                "modified": meta
                    .and_then(|m| m.modified().ok())
                    .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
                    .map(|d| d.as_millis() as u64)
                    .unwrap_or(0),
            })
        })
        .collect();
    let shared = app.state::<Arc<Shared>>();
    if let Ok(mut d) = shared.dropped.lock() {
        *d = paths;
    }
    let detail = serde_json::json!({ "files": files, "x": x, "y": y });
    if let Some(w) = app.get_webview_window(crate::window::MAIN) {
        let _ = w.eval(format!(
            "window.dispatchEvent(new CustomEvent('dashbord-desktop:file-drop', {{ detail: {detail} }}))"
        ));
    }
}
