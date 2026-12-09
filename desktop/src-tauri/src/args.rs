//! Command line and `dashbord://` deep links (docs/plans/desktop-app.md §6.3).
//!
//! A second launch is forwarded to the running instance by the single-instance plugin, so these
//! also work as WM key bindings: `dashbord-desktop --toggle`, `dashbord-desktop --command`,
//! `xdg-open dashbord://open/notes`.

use std::sync::Arc;

use tauri::{AppHandle, Manager};

use crate::state::Shared;
use crate::window;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Action {
    Toggle,
    Command,
    Show,
    Route(String),
}

/// Parses argv (program name included). `--hidden` only matters at first launch (see `is_hidden`).
pub fn parse(argv: &[String]) -> Vec<Action> {
    let mut out = Vec::new();
    for a in argv.iter().skip(1) {
        match a.as_str() {
            "--toggle" => out.push(Action::Toggle),
            "--command" => out.push(Action::Command),
            "--show" => out.push(Action::Show),
            s if s.starts_with("dashbord:") => {
                if let Some(act) = parse_url(s) {
                    out.push(act);
                }
            }
            _ => {}
        }
    }
    out
}

pub fn is_hidden(argv: &[String]) -> bool {
    argv.iter().any(|a| a == "--hidden")
}

/// dashbord://open/<module>[/<tab>…] and dashbord://command. Only route-safe characters pass, so a
/// link can never inject script into the page.
pub fn parse_url(s: &str) -> Option<Action> {
    let u = url::Url::parse(s).ok()?;
    if u.scheme() != "dashbord" {
        return None;
    }
    let host = u.host_str().unwrap_or("");
    let path = u.path().trim_matches('/');
    match host {
        "command" => Some(Action::Command),
        "show" | "" if path.is_empty() => Some(Action::Show),
        "open" => {
            if path.is_empty() {
                return Some(Action::Show);
            }
            let ok = path.len() <= 200
                && path
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || matches!(c, '/' | '-' | '_' | '.' | ':'));
            ok.then(|| Action::Route(path.to_string()))
        }
        _ => None,
    }
}

pub fn run(app: &AppHandle, actions: Vec<Action>) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    for a in actions {
        match a {
            Action::Toggle => window::toggle_main(app),
            Action::Command => window::open_palette(app),
            Action::Show => window::show_main(app),
            Action::Route(r) => window::open_route(app, &shared, &r),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn argv(a: &[&str]) -> Vec<String> {
        std::iter::once("dashbord-desktop")
            .chain(a.iter().copied())
            .map(String::from)
            .collect()
    }

    #[test]
    fn cli_flags() {
        assert_eq!(parse(&argv(&["--toggle"])), vec![Action::Toggle]);
        assert_eq!(
            parse(&argv(&["--command", "--hidden"])),
            vec![Action::Command]
        );
        assert!(is_hidden(&argv(&["--hidden"])));
    }

    #[test]
    fn deep_links() {
        assert_eq!(
            parse_url("dashbord://open/notes"),
            Some(Action::Route("notes".into()))
        );
        assert_eq!(
            parse_url("dashbord://open/schedule/agenda"),
            Some(Action::Route("schedule/agenda".into()))
        );
        assert_eq!(parse_url("dashbord://command"), Some(Action::Command));
        assert_eq!(parse_url("dashbord://open/"), Some(Action::Show));
        assert_eq!(parse_url("dashbord://open/x');alert(1)//"), None);
        assert_eq!(parse_url("https://open/notes"), None);
    }
}
