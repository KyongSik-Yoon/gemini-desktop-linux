# patches

crates.io 판을 조금 고친 사본이다. `ui/Cargo.toml`의 `[patch.crates-io]`로 붙인다.

## iced_exwlshell 0.21.4 (MIT, https://github.com/waycrate/exwlshelleventloop)

`src/ime_preedit.rs` 한 곳만 다르다.

- 원래: 조합 중인 글자를 뒤집어 그린다(글자는 창 바탕색, 그 뒤에 글자색 네모).
  창 바탕이 투명한 layer-shell 표면에서는 글자가 안 보이고 네모만 보인다.
- 고침: 글자는 글자색 그대로, 아래에 밑줄만 긋는다.

## iced_wgpu 0.14.0 (MIT, https://github.com/iced-rs/iced)

두 곳이 다르다.

- `src/window/compositor.rs`: 화면 형식을 고를 때 `Rgb10a2Unorm`을 뺀다.
  원래는 드라이버가 먼저 내놓는 것을 골랐는데, 10비트 화면 형식은 투명도가 2비트(네 단계)뿐이다.
  그래서 투명한 창의 둥근 가장자리에 검은 점이 생겼다(Mesa 26 에서 확인).
- `src/shader/image.wgsl`: 그림 귀퉁이를 `round` 대신 `floor(x + 0.5)`로 맞춘다.
  1.5배 화면에서 아이콘이 1픽셀 늘거나 줄어 흐려지던 것을 고친다.

## 판을 올릴 때

새 판을 복사한 뒤 위에 적은 곳만 다시 고친다. 라이브러리 쪽에서 고쳐졌으면 사본을 지운다.
