#!/bin/sh
# 릴리즈 노트 관리 스크립트:
#   sh scripts/release-notes.sh promote <version> [date] [changelog]
#   sh scripts/release-notes.sh extract <tag> [output_file] [changelog]
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cmd=${1:-}
[ -n "$cmd" ] || { echo "사용: $0 <promote|extract> ..." >&2; exit 2; }
shift

repo_url() {
  if [ -n "${GITHUB_REPOSITORY:-}" ]; then
    printf 'https://github.com/%s' "$GITHUB_REPOSITORY"
    return
  fi
  url=$(git -C "$root" remote get-url origin 2>/dev/null || true)
  case "$url" in
    git@github.com:*)
      url="https://github.com/${url#git@github.com:}"
      ;;
  esac
  url=${url%.git}
  if [ -n "$url" ]; then
    printf '%s' "$url"
  else
    printf 'https://github.com/KyongSik-Yoon/gemini-desktop-linux'
  fi
}

find_prev_tag() {
  target="$1"
  if git -C "$root" rev-parse -q --verify "refs/tags/$target" >/dev/null 2>&1; then
    prev=$(git -C "$root" describe --tags --abbrev=0 "${target}^" 2>/dev/null || true)
    if [ -n "$prev" ]; then
      printf '%s' "$prev"
      return
    fi
  fi
  git -C "$root" tag -l 'v*' --sort=-v:refname 2>/dev/null | awk -v t="$target" '
    $0 == t { seen = 1; next }
    seen { print; exit }
    !seen && first == "" { first = $0 }
    END { if (!seen && first != "") print first }
  '
}

extract_section_raw() {
  file="$1"
  heading="$2"
  [ -f "$file" ] || return 0
  awk -v h="$heading" '
    BEGIN { in_sec = 0 }
    /^## \[/ {
      if (in_sec) exit
      if (index($0, "## [" h "]") == 1) { in_sec = 1; next }
    }
    /^\[[^]]+\]: https?:\/\// {
      if (in_sec) exit
    }
    in_sec { print }
  ' "$file" | awk '
    # 단일 줄 HTML 주석 제거 후 앞뒤 빈 줄 트리밍
    /^[[:space:]]*<!--.*-->[[:space:]]*$/ { next }
    { lines[++n] = $0 }
    END {
      start = 1
      while (start <= n && lines[start] ~ /^[[:space:]]*$/) start++
      end = n
      while (end >= start && lines[end] ~ /^[[:space:]]*$/) end--
      for (i = start; i <= end; i++) print lines[i]
    }
  '
}

cmd_promote() {
  ver=${1:-}
  date_str=${2:-$(date -u +%Y-%m-%d)}
  changelog=${3:-"$root/CHANGELOG.md"}
  ver=${ver#v}
  if ! printf '%s' "$ver" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
    echo "사용: $0 promote <major.minor.patch> [YYYY-MM-DD] [changelog]" >&2
    exit 2
  fi
  tag="v${ver}"
  [ -f "$changelog" ] || { echo "CHANGELOG.md 없음: $changelog (건너뜀)" >&2; exit 0; }

  # 이미 해당 버전 섹션이 있으면 멱등하게 종료
  if grep -Eq "^## \[(v)?${ver}\]" "$changelog"; then
    echo "CHANGELOG.md에 이미 [${tag}] 섹션이 있어 승격을 건너뜁니다."
    exit 0
  fi

  unreleased=$(extract_section_raw "$changelog" "Unreleased")
  if [ -z "$unreleased" ]; then
    echo "CHANGELOG.md의 [Unreleased] 섹션이 비어 있어 승격을 건너뜁니다."
    exit 0
  fi

  prev_tag=$(find_prev_tag "$tag")
  rurl=$(repo_url)
  tmp="${changelog}.tmp.$$"

  awk -v tag="$tag" -v d="$date_str" -v prev="$prev_tag" -v rurl="$rurl" '
    BEGIN { promoted = 0; updated_links = 0 }
    /^## \[Unreleased\]/ && !promoted {
      print "## [Unreleased]"
      print ""
      print "<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->"
      print ""
      print "## [" tag "] - " d
      promoted = 1
      next
    }
    promoted == 1 && /^[[:space:]]*<!--.*-->[[:space:]]*$/ {
      # Unreleased 바로 아래 안내 주석은 새 버전 섹션으로 옮기지 않음
      promoted = 2
      next
    }
    promoted == 1 && $0 !~ /^[[:space:]]*$/ {
      promoted = 2
    }
    /^\[Unreleased\]: https?:\/\// && !updated_links {
      print "[Unreleased]: " rurl "/compare/" tag "...HEAD"
      if (prev != "") {
        print "[" tag "]: " rurl "/compare/" prev "..." tag
      }
      updated_links = 1
      next
    }
    { print }
  ' "$changelog" > "$tmp"
  mv "$tmp" "$changelog"
  echo "Promoted [Unreleased] -> [${tag}] - ${date_str}"
}

cmd_extract() {
  raw_tag=${1:-}
  out=${2:-}
  changelog=${3:-"$root/CHANGELOG.md"}
  [ -n "$raw_tag" ] || { echo "사용: $0 extract <tag> [output_file] [changelog]" >&2; exit 2; }
  ver=${raw_tag#v}
  tag="v${ver}"
  prev_tag=$(find_prev_tag "$tag")
  rurl=$(repo_url)

  body=$(extract_section_raw "$changelog" "$tag")
  if [ -z "$body" ]; then
    body=$(extract_section_raw "$changelog" "$ver")
  fi

  emit() {
    if [ -n "$body" ]; then
      printf '%s\n' "$body"
    else
      echo "## Changes"
      echo ""
      if git -C "$root" rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then
        end_ref="$tag"
      else
        end_ref="HEAD"
      fi
      if [ -n "$prev_tag" ]; then
        range="${prev_tag}..${end_ref}"
        commits=$(git -C "$root" log "$range" --no-merges --pretty=format:'- %s (`%h`)' | grep -Ev '^- chore: v[0-9]+\.[0-9]+\.[0-9]+' || true)
      else
        commits=$(git -C "$root" log -n 20 "$end_ref" --no-merges --pretty=format:'- %s (`%h`)' | grep -Ev '^- chore: v[0-9]+\.[0-9]+\.[0-9]+' || true)
      fi
      if [ -n "$commits" ]; then
        printf '%s\n' "$commits"
      else
        echo "- Maintenance release."
      fi
    fi

    echo ""
    echo "## Install / Update"
    echo ""
    printf 'Download `gemini-desktop-linux-%s-linux-x86_64.tar.gz` below (verify with `SHA256SUMS.txt`), or pull `main` and run `./install.sh`.\n' "$tag"
    if [ -n "$prev_tag" ]; then
      echo ""
      printf '**Full Changelog**: %s/compare/%s...%s\n' "$rurl" "$prev_tag" "$tag"
    fi
  }

  if [ -n "$out" ] && [ "$out" != "-" ]; then
    emit > "$out"
  else
    emit
  fi
}

case "$cmd" in
  promote) cmd_promote "$@" ;;
  extract) cmd_extract "$@" ;;
  *)
    echo "알 수 없는 명령: $cmd (promote 또는 extract 사용)" >&2
    exit 2
    ;;
esac
