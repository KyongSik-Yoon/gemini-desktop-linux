//! 글이 차지할 크기를 잰다. 떠 있는 창은 그릴 것과 정확히 같은 크기여야 한다:
//! 더 크면 투명한 자리가 클릭을 막고, 더 작으면 글이 잘린다.

use iced::advanced::graphics::text::Paragraph;
use iced::advanced::text::{self, Paragraph as _};
use iced::{Font, Pixels, Size, alignment};

pub(super) const LINE: f32 = 1.4;

fn bounds(content: &str, width: f32, size: f32, font: Font) -> Size {
    Paragraph::with_text(text::Text {
        content,
        bounds: Size::new(width, f32::INFINITY),
        size: Pixels(size),
        line_height: text::LineHeight::Relative(LINE),
        font,
        align_x: text::Alignment::Default,
        align_y: alignment::Vertical::Top,
        shaping: text::Shaping::Advanced,
        wrapping: text::Wrapping::WordOrGlyph,
    })
    .min_bounds()
}

/// `width` 안에서 줄을 바꿔 적었을 때의 높이.
pub(super) fn height(content: &str, width: f32, size: f32, font: Font) -> f32 {
    bounds(content, width, size, font).height.ceil()
}

/// 한 줄로 적었을 때의 폭.
pub(super) fn width(content: &str, size: f32, font: Font) -> f32 {
    bounds(content, f32::INFINITY, size, font).width.ceil()
}
