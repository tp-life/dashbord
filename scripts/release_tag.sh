#!/usr/bin/env bash
# Create an annotated release tag and push it; the push triggers .github/workflows/release.yml.
#
#   TAG=v1.2.3   explicit tag (otherwise bump the latest v* tag)
#   BUMP=patch   patch | minor | major  (default patch; first release is v0.1.0)
#   PRE=rc.1     pre-release suffix -> v1.2.3-rc.1 (published as a GitHub pre-release)
#   BRANCH=main  branch releases must be cut from; ALLOW_ANY_BRANCH=1 skips the check
#   YES=1        skip the confirmation prompt
set -euo pipefail

REMOTE="${REMOTE:-origin}"
BRANCH="${BRANCH:-main}"
BUMP="${BUMP:-patch}"

die() { echo "错误：$*" >&2; exit 1; }

cd "$(git rev-parse --show-toplevel)"

current="$(git rev-parse --abbrev-ref HEAD)"
if [ "${ALLOW_ANY_BRANCH:-0}" != 1 ] && [ "$current" != "$BRANCH" ]; then
  die "当前在 $current 分支，发版需在 $BRANCH 上进行（或 ALLOW_ANY_BRANCH=1）"
fi

[ -z "$(git status --porcelain)" ] || die "工作区有未提交的改动"

git fetch --quiet --tags "$REMOTE"
if upstream="$(git rev-parse --abbrev-ref --symbolic-full-name '@{u}' 2>/dev/null)"; then
  [ "$(git rev-parse HEAD)" = "$(git rev-parse "$upstream")" ] \
    || die "本地 $current 与 $upstream 不一致，请先 pull / push"
else
  die "$current 没有上游分支，请先推送"
fi

existing="$(git for-each-ref --count=1 --points-at=HEAD --format="%(refname:short)" "refs/tags/v[0-9]*")"
[ -z "$existing" ] || die "当前提交已经是 ${existing}，没有新提交可发布"

if [ -n "${TAG:-}" ]; then
  tag="$TAG"
  [[ "$tag" == v* ]] || tag="v$tag"
else
  latest="$(git tag --list 'v[0-9]*' --sort=-v:refname | grep -Ev -- '-' | head -n1 || true)"
  if [ -z "$latest" ]; then
    tag="v0.1.0"
  else
    IFS=. read -r major minor patch <<<"${latest#v}"
    case "$BUMP" in
      major) major=$((major + 1)); minor=0; patch=0 ;;
      minor) minor=$((minor + 1)); patch=0 ;;
      patch) patch=$((patch + 1)) ;;
      *) die "BUMP 只能是 patch / minor / major" ;;
    esac
    tag="v$major.$minor.$patch"
  fi
  [ -z "${PRE:-}" ] || tag="$tag-$PRE"
fi

[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || die "标签格式应为 vX.Y.Z[-pre]：$tag"
git rev-parse -q --verify "refs/tags/$tag" >/dev/null && die "标签 $tag 已存在"

prev="$(git describe --tags --abbrev=0 2>/dev/null || true)"
echo "将在 $(git rev-parse --short HEAD)（${current}）上创建 ${tag} 并推送到 ${REMOTE}${prev:+，上一个标签 ${prev}}"
if [ -n "$prev" ]; then
  git --no-pager log --oneline -n 20 "$prev..HEAD"
fi

if [ "${YES:-0}" != 1 ]; then
  read -r -p "确认发布？[y/N] " ans || ans=""
  [[ "$ans" =~ ^[Yy]$ ]] || { echo "已取消"; exit 1; }
fi

git tag -a "$tag" -m "Dashbord $tag"
if ! git push "$REMOTE" "$tag"; then
  git tag -d "$tag" >/dev/null
  die "推送失败，已删除本地标签 $tag"
fi

echo "已推送 ${tag}，GitHub Actions 正在构建发布。"
url="$(git remote get-url "$REMOTE" 2>/dev/null || true)"
if [[ "$url" == *github.com* ]]; then
  repo="$(sed -E 's#(git@|https://)github.com[:/]##; s#\.git$##' <<<"$url")"
  echo "进度：https://github.com/$repo/actions/workflows/release.yml"
fi
