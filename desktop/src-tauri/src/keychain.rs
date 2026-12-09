//! Optional master key storage in the system key ring (docs/plans/desktop-app.md §7).
//!
//! `file` mode (default) leaves `<data_dir>/master.key` alone. `keychain` mode moves the 32 raw
//! bytes into macOS Keychain / Linux Secret Service and the shell hands them to the backend through
//! `--master-key-fd`. While in keychain mode `<data_dir>/master.key.keychain` exists, so a headless
//! start refuses to run instead of generating a new key (internal/crypto.KeychainMarker).
//!
//! No IPC command ever returns the key; migrate / revert are confirmed in native dialogs.

use std::fs;
use std::io::Write;
use std::path::PathBuf;

use sha2::{Digest, Sha256};

use crate::config;

const SERVICE: &str = "com.dashbord.panel";
const ACCOUNT: &str = "master-key";
pub const MARKER: &str = "master.key.keychain";

fn entry() -> keyring::Result<keyring::Entry> {
    // One entry per data directory, so other data directories never touch the default one's key.
    let dir = config::data_dir();
    let default = dirs::home_dir().map(|h| h.join(".dashbord"));
    let account =
        if default.as_deref().map(crate::sidecar::dir_id) == Some(crate::sidecar::dir_id(&dir)) {
            ACCOUNT.to_string()
        } else {
            format!("{ACCOUNT}:{}", crate::sidecar::dir_id(&dir))
        };
    keyring::Entry::new(SERVICE, &account)
}

pub fn key_path() -> PathBuf {
    config::data_dir().join("master.key")
}

fn marker_path() -> PathBuf {
    config::data_dir().join(MARKER)
}

/// Writes, reads back and deletes a probe entry. Err carries a user-facing reason
/// (no Secret Service, locked key ring, denied access…).
pub fn self_test() -> Result<(), String> {
    let probe = keyring::Entry::new(SERVICE, "self-test").map_err(reason)?;
    probe.set_secret(b"dashbord").map_err(reason)?;
    let back = probe.get_secret().map_err(reason)?;
    let _ = probe.delete_credential();
    if back != b"dashbord" {
        return Err("系统钥匙串读回的数据不一致".into());
    }
    Ok(())
}

fn reason(e: keyring::Error) -> String {
    match e {
        keyring::Error::NoStorageAccess(_) | keyring::Error::PlatformFailure(_) => {
            format!("系统钥匙串不可用或未解锁（Linux 需要 gnome-keyring / KWallet / KeePassXC 提供 Secret Service）：{e}")
        }
        keyring::Error::NoEntry => "系统钥匙串中没有 Dashbord 主密钥".into(),
        other => format!("系统钥匙串出错：{other}"),
    }
}

/// The key from the key ring (keychain mode startup).
pub fn load() -> Result<Vec<u8>, String> {
    let key = entry().map_err(reason)?.get_secret().map_err(reason)?;
    if key.len() != 32 {
        return Err("系统钥匙串中的主密钥长度不正确".into());
    }
    Ok(key)
}

/// Copies master.key into the key ring and verifies it. Does not delete the file: that happens in
/// `finish_migrate` once the backend proved it starts with the key ring copy.
pub fn copy_file_to_keyring() -> Result<Vec<u8>, String> {
    let key = fs::read(key_path()).map_err(|e| format!("读取 master.key 失败：{e}"))?;
    if key.len() != 32 {
        return Err("master.key 长度不正确".into());
    }
    let e = entry().map_err(reason)?;
    e.set_secret(&key).map_err(reason)?;
    let back = e.get_secret().map_err(reason)?;
    if Sha256::digest(&back) != Sha256::digest(&key) {
        let _ = e.delete_credential();
        return Err("写入系统钥匙串后读回校验失败".into());
    }
    Ok(key)
}

/// After a successful restart in keychain mode: marker first, then wipe and remove master.key.
pub fn finish_migrate() -> Result<(), String> {
    write_private(&marker_path(), MARKER_TEXT.as_bytes())
        .map_err(|e| format!("写入标记文件失败：{e}"))?;
    let path = key_path();
    if let Ok(mut f) = fs::OpenOptions::new().write(true).open(&path) {
        let _ = f.write_all(&[0u8; 32]);
        let _ = f.sync_all();
    }
    fs::remove_file(&path).map_err(|e| format!("删除 master.key 失败：{e}"))?;
    config::update(|c| c.key_storage = config::KeyStorage::Keychain);
    Ok(())
}

/// Undoes a failed migration attempt (the file is still there).
pub fn abort_migrate() {
    if let Ok(e) = entry() {
        let _ = e.delete_credential();
    }
}

/// Writes the key ring copy back to master.key and leaves keychain mode. The key ring entry is
/// removed by `finish_revert` after the backend restarted from the file.
pub fn restore_file() -> Result<(), String> {
    let key = load()?;
    write_private(&key_path(), &key).map_err(|e| format!("写回 master.key 失败：{e}"))?;
    let _ = fs::remove_file(marker_path());
    config::update(|c| c.key_storage = config::KeyStorage::File);
    Ok(())
}

pub fn finish_revert() {
    if let Ok(e) = entry() {
        let _ = e.delete_credential();
    }
}

const MARKER_TEXT: &str = "Dashbord 主密钥保存在系统钥匙串中（桌面端「设置 › 桌面端」可导出回 master.key）。\n请勿删除本文件：删除后无头启动会生成新的主密钥，已加密的凭据将无法解密。\n";

fn write_private(path: &std::path::Path, data: &[u8]) -> std::io::Result<()> {
    let tmp = path.with_extension("tmp");
    {
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create(true).truncate(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        let mut f = opts.open(&tmp)?;
        f.write_all(data)?;
        f.sync_all()?;
    }
    fs::rename(tmp, path)
}

/// End-to-end key ring flow against the real Secret Service / Keychain and the real backend binary.
/// Ignored by default (touches the user's key ring, under a per-test-directory entry it removes):
/// DASHBORD_DESKTOP_BACKEND=…/dashbord-backend-<triple> cargo test -- --ignored keychain_roundtrip
#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    #[ignore]
    fn keychain_roundtrip() {
        let dir = std::env::temp_dir().join(format!("dashbord-kc-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        std::env::set_var("DASHBORD_DATA_DIR", &dir);
        std::env::set_var("DASHBORD_ADDR", "127.0.0.1:19873");
        std::env::set_var("DASHBORD_PROXYD_CONSOLE_ADDR", "off");
        let key = [7u8; 32];
        fs::write(key_path(), key).unwrap();

        self_test().expect("key ring available");
        let copied = copy_file_to_keyring().expect("copy into key ring");
        assert_eq!(copied, key);

        // The backend starts from the piped key and never creates master.key on its own.
        let mut b = crate::sidecar::start(Some(&copied)).expect("start with key ring key");
        finish_migrate().expect("finish migrate");
        assert!(!key_path().exists(), "master.key removed");
        assert!(dir.join(MARKER).exists(), "marker written");
        assert_eq!(load().unwrap(), key);
        b.stop();

        // A headless start now refuses instead of minting a new key.
        let out = std::process::Command::new(std::env::var("DASHBORD_DESKTOP_BACKEND").unwrap())
            .env("DASHBORD_DATA_DIR", &dir)
            .env("DASHBORD_ADDR", "127.0.0.1:19874")
            .output()
            .unwrap();
        assert!(!out.status.success());
        assert!(
            String::from_utf8_lossy(&out.stderr).contains("钥匙串"),
            "{}",
            String::from_utf8_lossy(&out.stderr)
        );
        assert!(!key_path().exists());

        restore_file().expect("restore");
        assert_eq!(fs::read(key_path()).unwrap(), key);
        assert!(!dir.join(MARKER).exists());
        finish_revert();
        assert!(load().is_err(), "key ring entry removed");
        let _ = fs::remove_dir_all(&dir);
    }
}
