#!/bin/sh
# release-notes.sh 의 credit·extract 시험. 임시 저장소에서만 돌고 네트워크를 쓰지 않는다.
#   sh scripts/release-notes-test.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GITHUB_REPOSITORY=owner/app
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

fail() { echo "실패: $1" >&2; [ ! -f CHANGELOG.md ] || cat CHANGELOG.md >&2; exit 1; }
has() { grep -Fqx -- "$1" "${2:-CHANGELOG.md}" || fail "이 줄이 없음: $1"; }

mkdir "$tmp/repo"
cd "$tmp/repo"
mkdir scripts
cp "$here/release-notes.sh" scripts/
git init -q -b main
echo '[]' > "$tmp/prs.json"

# pr <번호> <이름> <봇?> <sed 식>: CHANGELOG 를 고친 PR 을 머지 커밋으로 합친다.
pr() {
  git switch -q -c "pr$1"
  echo "$1" > "file$1"
  sed "$4" CHANGELOG.md > "$tmp/new" && cat "$tmp/new" > CHANGELOG.md
  git add -A && git commit -qm "pr $1"
  git switch -q main
  git merge -q --no-ff -m "Merge pull request #$1" "pr$1"
  jq --argjson n "$1" --arg l "$2" --argjson b "$3" --arg o "$(git rev-parse HEAD)" \
    '. + [{number: $n, author: {login: $l, is_bot: $b}, mergeCommit: {oid: $o}}]' "$tmp/prs.json" > "$tmp/new"
  cat "$tmp/new" > "$tmp/prs.json"
}
add() { printf '/^### Features/a\\\n- **%s**: Text.' "$1"; }

cat > CHANGELOG.md <<'T'
# Changelog

## [Unreleased]

### Features

- **Ours**: Text.

## [v1.0.0] - 2026-01-01

- **Old**: Text.
T
git add -A && git commit -qm init
pr 1 early false "$(add Early)"
git tag v1.0.0

pr 2 owner false "$(add 'Owner Work')"
pr 3 'app/robot' true "$(add 'Robot Work')"
pr 4 alice false "$(add 'Alice (New) [x]')"
pr 5 bob-b false 's/^- \*\*Ours\*\*: Text\./- **Ours**: Better text./'
pr 6 alice false ''
# 합친 뒤에 우리가 문장을 다듬어도 제목이 같으면 알아본다.
sed 's/^\(- \*\*Alice.*\) Text\./\1 Polished text./' CHANGELOG.md > "$tmp/new" && cat "$tmp/new" > CHANGELOG.md
git commit -qam polish

cp CHANGELOG.md "$tmp/before"
if sh scripts/release-notes.sh credit 1.1.0 CHANGELOG.md "$tmp/prs.json" 2>/dev/null; then fail "섹션이 없는데 성공함"; fi
cmp -s CHANGELOG.md "$tmp/before" || fail "실패했는데 파일이 바뀜"

sh scripts/release-notes.sh promote 1.1.0 2026-02-02 >/dev/null
cp CHANGELOG.md "$tmp/before"
mkdir "$tmp/bin" && printf '#!/bin/sh\nexit 1\n' > "$tmp/bin/gh" && chmod +x "$tmp/bin/gh"
if PATH="$tmp/bin:$PATH" sh scripts/release-notes.sh credit 1.1.0 2>/dev/null; then fail "gh 가 실패했는데 성공함"; fi
cmp -s CHANGELOG.md "$tmp/before" || fail "gh 가 실패했는데 파일이 바뀜"

sh scripts/release-notes.sh credit 1.1.0 CHANGELOG.md "$tmp/prs.json" >/dev/null
url=https://github.com/owner/app/pull
has "- **Alice (New) [x]**: Polished text. By [@alice](https://github.com/alice) ([#4]($url/4))."
has "- **Ours**: Better text."
has "- **Owner Work**: Text."
has "- **Robot Work**: Text."
has "- **Early**: Text."
has "Thank you to [@alice](https://github.com/alice) for two pull requests in this release: [#4]($url/4), [#6]($url/6)."
has "Thank you to [@bob-b](https://github.com/bob-b) for one pull request in this release: [#5]($url/5)."
[ "$(grep -c '^### Contributors' CHANGELOG.md)" = 1 ] || fail "Contributors 가 하나가 아님"
[ "$(grep -n '^### Contributors' CHANGELOG.md | cut -d: -f1)" -lt "$(grep -n '^## \[v1.0.0\]' CHANGELOG.md | cut -d: -f1)" ] ||
  fail "Contributors 가 지난 버전에 들어감"

cp CHANGELOG.md "$tmp/before"
sh scripts/release-notes.sh credit 1.1.0 CHANGELOG.md "$tmp/prs.json" >/dev/null
cmp -s CHANGELOG.md "$tmp/before" || fail "두 번 돌리면 겹쳐 적음"

git commit -qam release && git tag v1.1.0
sh scripts/release-notes.sh extract v1.1.0 "$tmp/notes.md"
has "- **Alice (New) [x]**: Polished text. By @alice ([#4]($url/4))." "$tmp/notes.md"

pr 7 owner false "$(add 'Owner Only')"
sh scripts/release-notes.sh promote 1.2.0 2026-03-03 >/dev/null
cp CHANGELOG.md "$tmp/before"
sh scripts/release-notes.sh credit 1.2.0 CHANGELOG.md "$tmp/prs.json" >/dev/null
cmp -s CHANGELOG.md "$tmp/before" || fail "외부 기여가 없는데 파일이 바뀜"

echo "[OK] 릴리즈 노트 시험 통과"
