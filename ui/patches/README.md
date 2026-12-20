# patches

crates.io 판을 조금 고친 사본이다. `ui/Cargo.toml`의 `[patch.crates-io]`로 붙인다.

## iced_exwlshell 0.21.4 (MIT, https://github.com/waycrate/exwlshelleventloop)

`src/ime_preedit.rs` 한 곳만 다르다.

- 원래: 조합 중인 글자를 뒤집어 그린다(글자는 창 바탕색, 그 뒤에 글자색 네모).
  창 바탕이 투명한 layer-shell 표면에서는 글자가 안 보이고 네모만 보인다.
- 고침: 글자는 글자색 그대로, 아래에 밑줄만 긋는다.

판을 올릴 때는 새 판을 복사한 뒤 이 한 곳만 다시 고친다.
