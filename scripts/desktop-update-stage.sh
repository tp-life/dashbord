#!/usr/bin/env bash
# 仅处理当前构建的桌面产物，输入依次为稳定版标签、平台和一个空的暂存目录。
# 输出签名及该平台的清单片段，缺包、重名、签名失败或标签格式错误立即中止，不联网发布。
set -euo pipefail
tag=${1:?缺少版本}
platform=${2:?缺少平台}
out=${3:?缺少暂存目录}
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
mkdir "$out"
shopt -s nullglob
targets=()
case "$platform" in
  darwin)
    # 通用包里的可执行文件已经过 codesign 检查。更新器需要包含顶层 .app 的归档，不能直接安装 DMG。
    COPYFILE_DISABLE=1 tar -czf "$out/Dashbord.app.tar.gz" -C desktop/src-tauri/target/universal-apple-darwin/release/bundle/macos Dashbord.app
    targets+=("darwin-aarch64=$out/Dashbord.app.tar.gz" "darwin-x86_64=$out/Dashbord.app.tar.gz")
    ;;
  linux-x86_64|linux-aarch64)
    for suffix in deb rpm AppImage; do
      case "$suffix" in
        AppImage) kind=appimage ;;
        *) kind=$suffix ;;
      esac
      files=(desktop/src-tauri/target/release/bundle/"$kind"/*."$suffix")
      [[ ${#files[@]} == 1 ]] || { echo "需要唯一的 $suffix 安装包" >&2; exit 1; }
      cp "${files[0]}" "$out/"
      targets+=("$platform-$kind=$out/${files[0]##*/}")
    done
    ;;
  *) echo "未知更新平台" >&2; exit 2 ;;
esac

# 直接执行锁定版本的 CLI，不在命令行打印私钥或密码。签名与版本绑定，避免清单误配。
for file in "$out"/*; do
  desktop/node_modules/.bin/tauri signer sign --app-version "${tag#v}" "$file" >/dev/null
done
unset TAURI_SIGNING_PRIVATE_KEY TAURI_SIGNING_PRIVATE_KEY_PASSWORD
node scripts/desktop-update-manifest.mjs "$tag" "${targets[@]}" > "$out/$platform.json"
