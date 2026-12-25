#!/usr/bin/env bash
# pack.sh — package Task Shelf as a managed connector (workbench-managed-v1).
#
#   ./pack.sh                     # this machine's platform
#   ./pack.sh linux/amd64 darwin/arm64 …
#   ALL=1 ./pack.sh               # linux/darwin × amd64/arm64
#
# Writes to dist/:
#   task-shelf_<version>_<os>_<arch>.tar.gz   one per platform: workbench-connector.json + bin/<os>_<arch>/task-shelf
#                                             (import it in 扩展中心 › 添加外部连接器 › 导入本地压缩包)
#   task-shelf_<version>_all.zip              every platform in one archive (bin/<os>_<arch>/task-shelf)
#   workbench-connector.json                  the offline manifest, to attach to a GitHub release
#   checksums.txt                             sha256 of every asset (the panel refuses unverified downloads)
# A GitHub release for 「从 GitHub 安装」 needs workbench-connector.json, the per-platform archives and checksums.txt.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
dist="$here/dist"
rm -rf "$dist"
mkdir -p "$dist"
platforms=("$@")
if [ ${#platforms[@]} -eq 0 ]; then
  if [ "${ALL:-}" = 1 ]; then platforms=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64); else platforms=("$(go env GOOS)/$(go env GOARCH)"); fi
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(cd "$here" && go run . --print-manifest) > "$work/workbench-connector.json"
version=$(sed -n 's/^  "version": "\([^"]*\)",\{0,1\}$/\1/p' "$work/workbench-connector.json")
cp "$work/workbench-connector.json" "$dist/"
mkdir -p "$work/all"
cp "$work/workbench-connector.json" "$work/all/"
for p in "${platforms[@]}"; do
  os=${p%/*} arch=${p#*/}
  pkg="$work/$os-$arch"
  mkdir -p "$pkg/bin/${os}_${arch}" "$work/all/bin/${os}_${arch}"
  (cd "$here" && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$pkg/bin/${os}_${arch}/task-shelf" .)
  cp "$work/workbench-connector.json" "$pkg/"
  cp "$pkg/bin/${os}_${arch}/task-shelf" "$work/all/bin/${os}_${arch}/"
  tar -C "$pkg" -czf "$dist/task-shelf_${version}_${os}_${arch}.tar.gz" workbench-connector.json bin
  echo "packed $os/$arch"
done
(cd "$work/all" && zip -qr "$dist/task-shelf_${version}_all.zip" workbench-connector.json bin)
(cd "$dist" && sha256sum -- * > checksums.txt 2>/dev/null || shasum -a 256 -- * > checksums.txt)
ls -l "$dist"
