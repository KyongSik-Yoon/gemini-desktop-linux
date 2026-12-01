#!/bin/sh
# 버전 올리기: gemini-ui 의 버전 문자열(Cargo.toml, Cargo.lock)을 한 번에 바꾼다. 사용: sh scripts/bump-version.sh 0.3.3
# release.yml 의 수동 실행(workflow_dispatch)과 로컬 릴리즈가 같은 스크립트를 쓴다.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
v=${1:-}
v=${v#v}
if ! printf '%s' "$v" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "사용: $0 <major.minor.patch>  (예: 0.3.3)" >&2; exit 2
fi

old=$(sed -n '0,/^version = "\(.*\)"$/s//\1/p' "$root/ui/Cargo.toml")
[ -n "$old" ] || { echo "ui/Cargo.toml 에서 현재 버전을 못 찾았다" >&2; exit 1; }
[ "$old" != "$v" ] || { echo "이미 v$v 이다" >&2; exit 1; }

sed -i "0,/^version = \"$old\"$/s//version = \"$v\"/" "$root/ui/Cargo.toml"
# Cargo.lock: name = "gemini-ui" 바로 다음 줄의 version 만 바꾼다.
awk -v old="$old" -v new="$v" '
  hit && $0 == "version = \"" old "\"" { print "version = \"" new "\""; hit = 0; next }
  { hit = ($0 == "name = \"gemini-ui\""); print }
' "$root/ui/Cargo.lock" > "$root/ui/Cargo.lock.tmp" && mv "$root/ui/Cargo.lock.tmp" "$root/ui/Cargo.lock"

grep -q "^version = \"$v\"$" "$root/ui/Cargo.toml" \
  && grep -A1 '^name = "gemini-ui"$' "$root/ui/Cargo.lock" | grep -q "^version = \"$v\"$" \
  || { echo "버전 갱신 실패" >&2; exit 1; }
echo "v$old → v$v"
