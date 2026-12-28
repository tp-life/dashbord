#!/usr/bin/env bash
# 本机演练桌面发布。无参数，依赖已安装的桌面依赖与后端，任何签名、验签或清单断言失败均非零退出。
# 只对临时目录内的模拟安装包签名，不修改原构建产物、不访问发布服务，也不使用已有的签名凭据。
set -euo pipefail
unset TAURI_SIGNING_PRIVATE_KEY TAURI_SIGNING_PRIVATE_KEY_PASSWORD
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
work=$PWD
bundle=desktop/src-tauri/target
mkdir -p "$bundle/universal-apple-darwin/release/bundle/macos/Dashbord.app"
ln -s "$root/scripts" scripts
ln -s "$root/desktop/node_modules" desktop/node_modules
desktop/node_modules/.bin/tauri signer generate --ci -p '' -w "$work/test.key" >/dev/null
DASHBORD_UPDATER_PUBKEY=$(cat test.key.pub)
export DASHBORD_UPDATER_PUBKEY

# 分开准备两种架构的安装包，复用和正式发布相同的目录布局、签名脚本及 Tauri 验签路径。
echo fixture > "$bundle/universal-apple-darwin/release/bundle/macos/Dashbord.app/test"
for family in darwin linux-x86_64 linux-aarch64; do
  if [[ "$family" != darwin ]]; then
    for kind in deb rpm appimage; do
      suffix=$kind
      if [[ "$kind" == appimage ]]; then suffix=AppImage; fi
      mkdir -p "$bundle/release/bundle/$kind"
      echo "$family-$kind" > "$bundle/release/bundle/$kind/Dashbord-$family.$suffix"
    done
  fi
  TAURI_SIGNING_PRIVATE_KEY="$(cat test.key)" TAURI_SIGNING_PRIVATE_KEY_PASSWORD='' \
    bash scripts/desktop-update-stage.sh v4.0.5 "$family" "$work/$family"
  DASHBORD_UPDATE_MANIFEST="$work/$family/$family.json" cargo test --locked \
    --manifest-path "$root/desktop/src-tauri/Cargo.toml" --test updates verify_release_files -- --ignored
  if [[ "$family" != darwin ]]; then mv "$bundle/release" "$work/$family/build"; fi
done
node scripts/desktop-update-merge.mjs v4.0.5 "$work" > latest.json
node -e 'const data = require("./latest.json"); require("node:assert")(data.version === "4.0.5" && Object.keys(data.platforms).length === 8)'

# 错误标签和缺少平台时必须阻止发布，避免向客户端提供残缺的清单。
if node scripts/desktop-update-merge.mjs v4.0.6 "$work" >/dev/null 2>&1; then
  echo "错误版本未被拒绝" >&2
  exit 1
fi
mv linux-aarch64/linux-aarch64.json incomplete.json
if node scripts/desktop-update-merge.mjs v4.0.5 "$work" >/dev/null 2>&1; then
  echo "缺失平台未被拒绝" >&2
  exit 1
fi
echo "桌面更新演练通过，已检查 8 个目标、版本不匹配与缺少平台。"
