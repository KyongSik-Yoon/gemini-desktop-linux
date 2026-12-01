@AGENTS.md

## GitHub Actions 에서 실행될 때

- 러너(ubuntu-latest)에는 화면 출력이 없다. UI 의 시각 확인은 하지 않고, PR 설명에 "로컬 시각 검증 필요"로 남긴다.
- Gemini OAuth 자격 증명(`~/.config/gemini-remote/`)은 주어지지 않는다. 실제 Gemini 계정에 붙는 동작(serve, 실서버 호출)은 돌리지 않는다.
- 변경을 마치기 전에 반드시 돌린다: `./scripts/perf-guard.sh --full`
  (정적 성능 가드 + `go vet`/`go test -race` + `cargo test`/`cargo clippy --all-targets -D warnings`)
- 커밋 메시지와 PR 설명은 한국어로 쓴다.
