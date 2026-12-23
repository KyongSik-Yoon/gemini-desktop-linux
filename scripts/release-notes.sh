#!/bin/sh
# 릴리즈 노트 관리 스크립트:
#   sh scripts/release-notes.sh promote <version> [date] [changelog]
#   sh scripts/release-notes.sh credit <version> [changelog] [prs.json]
#   sh scripts/release-notes.sh extract <tag> [output_file] [changelog]
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cmd=${1:-}
[ -n "$cmd" ] || { echo "사용: $0 <promote|credit|extract> ..." >&2; exit 2; }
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

# 지난 태그 뒤에 합쳐진 외부 기여자의 PR 을 찾아 해당 버전 섹션에 이름을 적는다.
# - PR 이 새로 넣은 항목(굵은 제목으로 찾음)의 끝에 이름과 번호를 붙인다.
# - 맞는 항목이 없어도 섹션 끝의 "### Contributors" 에는 모두 적는다.
# prs.json 은 시험용이다. 없으면 gh 로 읽는다. 읽지 못하면 이름이 말없이 빠지지 않게 실패한다.
cmd_credit() {
  ver=${1:-}
  changelog=${2:-"$root/CHANGELOG.md"}
  prs=${3:-}
  [ -n "$ver" ] || { echo "사용: $0 credit <version> [changelog] [prs.json]" >&2; exit 2; }
  ver=${ver#v}
  tag="v${ver}"
  rurl=$(repo_url)
  repo=${rurl#https://github.com/}
  owner=${repo%%/*}
  prev_tag=$(find_prev_tag "$tag")
  end_ref=HEAD
  if git -C "$root" rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then end_ref="$tag"; fi

  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  if [ -n "$prs" ]; then
    cp "$prs" "$work/prs.json"
  else
    gh pr list -R "$repo" --state merged --limit 1000 --json number,author,mergeCommit > "$work/prs.json"
  fi
  git -C "$root" rev-list "${prev_tag:+$prev_tag..}$end_ref" > "$work/range"
  jq -r --arg owner "$owner" '
    sort_by(.number)[]
    | select(.mergeCommit != null and (.author.is_bot | not) and .author.login != $owner)
    | "\(.mergeCommit.oid) \(.number) \(.author.login)"' "$work/prs.json" > "$work/all"
  awk 'NR == FNR { in_range[$1] = 1; next } $1 in in_range' "$work/range" "$work/all" > "$work/external"
  if [ ! -s "$work/external" ]; then
    echo "외부 기여자의 PR 이 없습니다 (${prev_tag:-처음}..${end_ref})."
    return
  fi
  if ! grep -Fq "## [${tag}]" "$changelog"; then
    echo "외부 기여자의 PR 이 있는데 CHANGELOG.md 에 [${tag}] 섹션이 없습니다. [Unreleased] 를 채워 주세요." >&2
    exit 1
  fi

  # PR 마다 새로 생긴 항목의 제목. 있던 항목을 고친 것(- 와 + 에 모두 나옴)은 뺀다.
  : > "$work/titles"
  while read -r oid num login; do
    git -C "$root" diff "${oid}^1" "$oid" -- CHANGELOG.md | awk -v num="$num" -v login="$login" '
      match($0, /^[+-]- \*\*[^*]+\*\*/) {
        title = substr($0, 2, RLENGTH - 1)
        if (substr($0, 1, 1) == "+") added[title] = 1; else removed[title] = 1
      }
      END { for (t in added) if (!(t in removed)) printf "%s\t%s\t%s\n", num, login, t }
    ' >> "$work/titles"
  done < "$work/external"

  awk -v tag="$tag" -v rurl="$rurl" '
    function who(login) { return "[@" login "](https://github.com/" login ")" }
    function pr(num) { return "[#" num "](" rurl "/pull/" num ")" }
    function thanks(   i, n, words, count) {
      if (written || has_contributors) return
      written = 1
      split("one two three four five six seven eight nine ten", words, " ")
      print "### Contributors\n"
      for (i = 1; i <= authors; i++) {
        n = total[order[i]]
        count = n <= 10 ? words[n] : n
        print "Thank you to " who(order[i]) " for " count " pull request" (n > 1 ? "s" : "") \
          " in this release: " list[order[i]] ".\n"
      }
    }
    FILENAME == ARGV[1] {
      if (!($3 in total)) order[++authors] = $3
      list[$3] = list[$3] (total[$3]++ ? ", " : "") pr($2)
      next
    }
    FILENAME == ARGV[2] {
      split($0, f, "\t")
      t_num[++titles] = f[1]; t_login[titles] = f[2]; t_text[titles] = f[3]
      next
    }
    FILENAME == ARGV[3] && FNR == 1 { pass++ }
    /^## \[/ || /^\[[^]]+\]: https?:\/\// {
      if (in_sec && pass == 2) thanks()
      in_sec = index($0, "## [" tag "]") == 1
    }
    pass == 1 {
      if (in_sec && /^### Contributors/) has_contributors = 1
      next
    }
    in_sec {
      for (i = 1; i <= titles; i++)
        if (index($0, t_text[i]) == 1 && !index($0, "/pull/" t_num[i] ")"))
          $0 = $0 " By " who(t_login[i]) " (" pr(t_num[i]) ")."
      blank = /^[[:space:]]*$/
    }
    { print }
    END { if (in_sec) { if (!blank) print ""; thanks() } }
  ' "$work/external" "$work/titles" "$changelog" "$changelog" > "$work/out"
  cat "$work/out" > "$changelog"
  echo "외부 기여자를 [${tag}] 에 적었습니다:"
  awk '{ print "  @" $3 " #" $2 }' "$work/external"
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
      # 릴리즈 페이지에서는 @이름 만 써야 GitHub 가 기여자로 알아본다.
      printf '%s\n' "$body" | sed -E 's#\[(@[A-Za-z0-9-]+)\]\(https://github\.com/[A-Za-z0-9-]+\)#\1#g'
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
  credit) cmd_credit "$@" ;;
  extract) cmd_extract "$@" ;;
  *)
    echo "알 수 없는 명령: $cmd (promote, credit, extract 중 하나)" >&2
    exit 2
    ;;
esac
