#!/usr/bin/env bash
# Multi-module Go release helper for pkg/workbench and modules/*.
#
# Usage:
#   scripts/release-workbench-modules.sh --version v0.1.0 --dry-run
#   scripts/release-workbench-modules.sh --version v0.1.0 --tag
#   scripts/release-workbench-modules.sh --version v0.1.0 --strip-replace
#
# Modes:
#   --dry-run        Print the topological tag plan and replace-strip plan without modifying git/files.
#   --tag            Create annotated git tags in dependency order:
#                    1) pkg/workbench/<ver>
#                    2) modules/hostkit/<ver>
#                    3) modules/<id>/<ver> (all remaining standalone modules)
#   --strip-replace  Rewrite local `replace` directives in modules/*/go.mod and root go.mod to require
#                    the published <ver> tags (used right before/after splitting repositories in S6).
set -euo pipefail

VERSION=""
MODE="dry-run"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) VERSION="${2:-}"; shift 2 ;;
    --dry-run) MODE="dry-run"; shift ;;
    --tag) MODE="tag"; shift ;;
    --strip-replace) MODE="strip-replace"; shift ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Usage: $0 --version vX.Y.Z [--dry-run|--tag|--strip-replace]" >&2
  exit 2
fi

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

# Topological order: kernel -> shared hostkit -> remaining standalone modules.
ORDERED_MODS=("pkg/workbench")
if [[ -f "modules/hostkit/go.mod" ]]; then
  ORDERED_MODS+=("modules/hostkit")
fi
for gm in modules/*/go.mod; do
  dir="$(dirname "$gm")"
  [[ "$dir" == "modules/hostkit" ]] && continue
  ORDERED_MODS+=("$dir")
done

echo "==> Workbench multi-module release plan (${VERSION}, mode=${MODE})"
for dir in "${ORDERED_MODS[@]}"; do
  tag="${dir}/${VERSION}"
  case "$MODE" in
    dry-run)
      echo "  [tag] ${tag}"
      ;;
    tag)
      if git rev-parse "$tag" >/dev/null 2>&1; then
        echo "  [skip] tag ${tag} already exists"
      else
        git tag -a "$tag" -m "Release ${tag}"
        echo "  [created] ${tag}"
      fi
      ;;
    strip-replace)
      if [[ "$dir" == "pkg/workbench" ]]; then
        continue
      fi
      echo "  [strip-replace] ${dir}/go.mod -> require ${VERSION}"
      (
        cd "$dir"
        go mod edit -dropreplace=github.com/tp-life/dashbord/pkg/workbench || true
        go mod edit -require="github.com/tp-life/dashbord/pkg/workbench@${VERSION}"
        if grep -q "github.com/tp-life/dashbord/modules/hostkit" go.mod; then
          go mod edit -dropreplace=github.com/tp-life/dashbord/modules/hostkit || true
          go mod edit -require="github.com/tp-life/dashbord/modules/hostkit@${VERSION}"
        fi
        if grep -q "github.com/tp-life/dashbord/modules/localsvc" go.mod; then
          go mod edit -dropreplace=github.com/tp-life/dashbord/modules/localsvc || true
          go mod edit -require="github.com/tp-life/dashbord/modules/localsvc@${VERSION}"
        fi
      )
      ;;
  esac
done

if [[ "$MODE" == "dry-run" ]]; then
  echo ""
  echo "Total modules: ${#ORDERED_MODS[@]}"
  echo "To cut tags locally:   $0 --version ${VERSION} --tag"
  echo "To push tags to git:   git push origin ${ORDERED_MODS[*]/%//${VERSION}}"
  echo "To pin published deps: $0 --version ${VERSION} --strip-replace"
fi
