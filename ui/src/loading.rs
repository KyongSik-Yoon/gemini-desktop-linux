//! 로딩 UI: 화면 형태에 맞춘 쉬머·펄스 스켈레톤과 소형 영역용 3점 미니 스피너.
//! 애니메이션 위상(`App::loading_phase`)은 실제 로딩 위젯이 화면에 떠 있을 때만
//! `window::frames()` 구독으로 갱신해 유휴 리소스 0 원칙을 지킨다.

use crate::theme::{AppTheme, font_medium, mix};
use crate::{CONTENT_MAX_WIDTH, Message, card_style};
use iced::gradient::Linear;
use iced::widget::{column, container, row, space, stack, text};
use iced::{Alignment, Background, Border, Color, Element, Fill, Gradient, Length, Padding, Radians};

/// 쉬머 한 주기(초). 느긋하지만 멈춰 보이지 않는 리듬.
pub(crate) const CYCLE_SECS: f32 = 1.45;

/// 테스트나 첫 프레임처럼 정지 프레임이 필요할 때의 기본 위상(빛줄기가 중앙 부근을 지나는 지점).
pub(crate) const STATIC_PHASE: f32 = 0.38;

/// 현재 테마(라이트·다크·Omarchy 커스텀)에서 스켈레톤 기본색과 쉬머 하이라이트색을 계산한다.
pub(crate) fn shimmer_palette(pal: &AppTheme) -> (Color, Color) {
    if pal.is_dark {
        let base = mix(pal.bg_canvas, pal.text_primary, 0.11);
        let hi = mix(pal.bg_canvas, pal.text_primary, 0.22);
        (base, hi)
    } else {
        let base = mix(pal.bg_canvas, pal.text_primary, 0.085);
        let hi = mix(pal.bg_canvas, Color::WHITE, 0.78);
        (base, hi)
    }
}

/// 수평에 가깝게 기울어진 선형 그라데이션 쉬머 + 미세한 밝기 호흡(펄스).
pub(crate) fn shimmer_bg(pal: &AppTheme, phase: f32, stagger: f32) -> Background {
    let (base, hi) = shimmer_palette(pal);
    let p = (phase - stagger).rem_euclid(1.0);
    // 미세한 전체 호흡(펄스)으로 뼈대가 살아 숨 쉬는 느낌을 보탠다.
    let pulse = 0.5 + 0.5 * (p * std::f32::consts::TAU).sin();
    let base_pulsed = mix(base, hi, pulse * 0.14);

    // 빛줄기 중심이 -0.35 -> 1.35 로 부드럽게 통과하도록 이동
    let center = -0.35 + p * 1.70;
    let half_w = 0.30;

    let sample = |pos: f32| -> Color {
        let d = ((pos - center).abs() / half_w).clamp(0.0, 1.0);
        // 코사인 프로필로 경계가 자연스럽게 풀림
        let k = 0.5 * (1.0 + (d * std::f32::consts::PI).cos());
        mix(base_pulsed, hi, k)
    };

    let candidates = [
        0.0,
        center - half_w,
        center - half_w * 0.5,
        center,
        center + half_w * 0.5,
        center + half_w,
        1.0,
    ];
    let mut grad = Linear::new(Radians(std::f32::consts::FRAC_PI_2 - 0.18));
    let mut last: Option<f32> = None;
    for raw in candidates {
        if !(0.0..=1.0).contains(&raw) {
            continue;
        }
        if last.is_some_and(|prev| (raw - prev).abs() < 0.005) {
            continue;
        }
        grad = grad.add_stop(raw, sample(raw));
        last = Some(raw);
    }
    if last.is_none_or(|prev| (1.0 - prev).abs() >= 0.005) {
        grad = grad.add_stop(1.0, sample(1.0));
    }
    Background::Gradient(Gradient::Linear(grad))
}

/// 스켈레톤 직사각형 블록(모서리 둥근 바).
pub(crate) fn bar(
    pal: &AppTheme,
    phase: f32,
    stagger: f32,
    width: Length,
    height: f32,
    radius: f32,
) -> Element<'static, Message> {
    let bg = shimmer_bg(pal, phase, stagger);
    container(space::horizontal())
        .width(width)
        .height(Length::Fixed(height))
        .style(move |_| container::Style {
            background: Some(bg),
            border: Border {
                radius: radius.into(),
                ..Border::default()
            },
            ..container::Style::default()
        })
        .into()
}

/// 부모 폭의 `num / den` 비율을 차지하는 스켈레톤 바(문장 폭 표현).
fn frac_bar(
    pal: &AppTheme,
    phase: f32,
    stagger: f32,
    num: u16,
    den: u16,
    height: f32,
    radius: f32,
) -> Element<'static, Message> {
    let rest = den.saturating_sub(num);
    if rest == 0 {
        return bar(pal, phase, stagger, Fill, height, radius);
    }
    row![
        bar(pal, phase, stagger, Length::FillPortion(num), height, radius),
        space::horizontal().width(Length::FillPortion(rest)),
    ]
    .width(Fill)
    .into()
}

/// 스켈레톤 원형 블록(아바타·아이콘 자리).
fn circle(pal: &AppTheme, phase: f32, stagger: f32, size: f32) -> Element<'static, Message> {
    bar(pal, phase, stagger, Length::Fixed(size), size, size / 2.0)
}

fn thin_divider(color: Color) -> Element<'static, Message> {
    container(space::horizontal())
        .width(Fill)
        .height(Length::Fixed(1.0))
        .style(move |_| container::Style {
            background: Some(Background::Color(color)),
            ..container::Style::default()
        })
        .into()
}

fn group_card_style(bg: Color, border_col: Color) -> container::Style {
    container::Style {
        background: Some(Background::Color(bg)),
        border: Border {
            radius: 18.0.into(),
            width: 1.0,
            color: border_col,
        },
        ..container::Style::default()
    }
}

/// 헤더 바로 아래에 붙는 2px 흐르는 인디터미네이트 진행선.
pub(crate) fn top_bar(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let p = phase.rem_euclid(1.0);
    let center = -0.25 + p * 1.50;
    let half_w = 0.24;
    let track = if pal.is_dark {
        Color::from_rgba(1.0, 1.0, 1.0, 0.05)
    } else {
        Color::from_rgba(0.0, 0.0, 0.0, 0.04)
    };
    let mut accent = pal.accent;
    accent.a = if pal.is_dark { 0.88 } else { 0.78 };

    let sample = |pos: f32| -> Color {
        let d = ((pos - center).abs() / half_w).clamp(0.0, 1.0);
        let k = 0.5 * (1.0 + (d * std::f32::consts::PI).cos());
        mix(track, accent, k)
    };

    let candidates = [0.0, center - half_w, center, center + half_w, 1.0];
    let mut grad = Linear::new(Radians(std::f32::consts::FRAC_PI_2));
    let mut last: Option<f32> = None;
    for raw in candidates {
        if !(0.0..=1.0).contains(&raw) {
            continue;
        }
        if last.is_some_and(|prev| (raw - prev).abs() < 0.005) {
            continue;
        }
        grad = grad.add_stop(raw, sample(raw));
        last = Some(raw);
    }
    if last.is_none_or(|prev| (1.0 - prev).abs() >= 0.005) {
        grad = grad.add_stop(1.0, sample(1.0));
    }

    container(space::horizontal())
        .width(Fill)
        .height(Length::Fixed(2.0))
        .style(move |_| container::Style {
            background: Some(Background::Gradient(Gradient::Linear(grad))),
            ..container::Style::default()
        })
        .into()
}

/// 3개의 점이 위상차를 두고 물결치는 미니 스피너(기본 `pal.accent`).
pub(crate) fn spinner(pal: &AppTheme, phase: f32, dot_size: f32) -> Element<'static, Message> {
    spinner_colored(pal, pal.accent, phase, dot_size)
}

/// 활성 점 색상을 지정할 수 있는 3점 웨이브 미니 스피너(버튼·배지 등 배경별 대비 대응).
pub(crate) fn spinner_colored(
    pal: &AppTheme,
    active: Color,
    phase: f32,
    dot_size: f32,
) -> Element<'static, Message> {
    let dim = if pal.is_dark {
        Color::from_rgba(active.r, active.g, active.b, 0.30)
    } else {
        Color::from_rgba(active.r, active.g, active.b, 0.26)
    };
    let mut r = row![]
        .spacing((dot_size * 0.72).max(3.0))
        .align_y(Alignment::Center);
    for i in 0..3 {
        let dp = (phase - i as f32 * 0.17).rem_euclid(1.0);
        // 0..0.55 구간에서 부드럽게 부풀어 오르고 0.55..1.0 은 쉬는 경쾌한 파형
        let wave = if dp < 0.55 {
            (dp / 0.55 * std::f32::consts::PI).sin().powf(1.6)
        } else {
            0.0
        };
        let color = mix(dim, active, wave);
        let sz = dot_size * (0.80 + 0.28 * wave);
        let box_sz = dot_size * 1.12;
        let dot = container(
            container(space::horizontal())
                .width(Length::Fixed(sz))
                .height(Length::Fixed(sz))
                .style(move |_| container::Style {
                    background: Some(Background::Color(color)),
                    border: Border {
                        radius: (sz / 2.0).into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
        )
        .width(Length::Fixed(box_sz))
        .height(Length::Fixed(box_sz))
        .center(Length::Fixed(box_sz));
        r = r.push(dot);
    }
    r.into()
}

/// 팝오버·인라인·더보기·대기 문구 등 소형 영역용 미니 스피너 + 텍스트.
pub(crate) fn inline<'a>(
    pal: &AppTheme,
    phase: f32,
    label: &'a str,
    text_size: f32,
    text_color: Color,
) -> Element<'a, Message> {
    let dot_size = (text_size * 0.36).clamp(4.0, 5.5);
    row![
        spinner(pal, phase, dot_size),
        text(label).size(text_size).color(text_color),
    ]
    .spacing(8)
    .align_y(Alignment::Center)
    .into()
}

/// 버튼 내부용 컴팩트 미니 스피너 + 미디엄 폰트 텍스트(활성 색 지정 가능).
pub(crate) fn inline_button<'a>(
    pal: &AppTheme,
    phase: f32,
    label: &'a str,
    text_size: f32,
    color: Color,
) -> Element<'a, Message> {
    let dot_size = (text_size * 0.34).clamp(3.6, 5.0);
    row![
        spinner_colored(pal, color, phase, dot_size),
        text(label).size(text_size).font(font_medium()).color(color),
    ]
    .spacing(6)
    .align_y(Alignment::Center)
    .into()
}

/// 대화 이력 로딩 스켈레톤(실제 채팅 레이아웃 1:1 — 우측 사용자 말풍선 + 좌측 Gemini 응답 2턴).
pub(crate) fn chat_history(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_user = pal.bg_user_bubble;

    let user_bubble = |stagger: f32, w1: f32, w2: Option<f32>| -> Element<'static, Message> {
        let mut lines = column![bar(pal, phase, stagger, Length::Fixed(w1), 12.0, 5.0)].spacing(8);
        if let Some(w) = w2 {
            lines = lines.push(bar(pal, phase, stagger + 0.04, Length::Fixed(w), 12.0, 5.0));
        }
        row![
            space::horizontal(),
            container(lines)
                .padding([13, 16])
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg_user)),
                    border: Border {
                        radius: iced::border::Radius {
                            top_left: 18.0,
                            top_right: 18.0,
                            bottom_left: 18.0,
                            bottom_right: 6.0,
                        },
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
        ]
        .width(Fill)
        .into()
    };

    let assistant_turn = |stagger: f32, widths: &[(u16, u16)]| -> Element<'static, Message> {
        let mut lines = column![].spacing(10).width(Fill);
        for (i, (num, den)) in widths.iter().enumerate() {
            lines = lines.push(frac_bar(
                pal,
                phase,
                stagger + 0.04 + i as f32 * 0.035,
                *num,
                *den,
                12.5,
                5.0,
            ));
        }
        row![
            circle(pal, phase, stagger, 26.0),
            column![
                bar(pal, phase, stagger + 0.02, Length::Fixed(108.0), 11.0, 4.0),
                lines,
            ]
            .spacing(12)
            .width(Fill),
        ]
        .spacing(12)
        .align_y(Alignment::Start)
        .width(Fill)
        .into()
    };

    let turns = column![
        user_bubble(0.0, 230.0, None),
        assistant_turn(0.08, &[(10, 10), (9, 10), (10, 10), (7, 10)]),
        user_bubble(0.24, 290.0, Some(165.0)),
        assistant_turn(0.32, &[(10, 10), (8, 10), (6, 10)]),
    ]
    .spacing(26)
    .width(Fill);

    container(
        container(turns)
            .max_width(CONTENT_MAX_WIDTH)
            .width(Fill)
            .padding(Padding {
                top: 26.0,
                right: 24.0,
                bottom: 24.0,
                left: 24.0,
            }),
    )
    .width(Fill)
    .height(Fill)
    .center_x(Fill)
    .into()
}

/// 사이드바 최근 대화 목록 초기 로딩 스켈레톤(7행).
pub(crate) fn sidebar_conversations(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let ratios: &[(u16, u16)] = &[
        (9, 10),
        (7, 10),
        (8, 10),
        (6, 10),
        (9, 10),
        (7, 10),
        (5, 10),
    ];
    let mut col = column![].spacing(4).padding([4, 6]);
    for (i, (num, den)) in ratios.iter().enumerate() {
        let st = i as f32 * 0.055;
        col = col.push(
            container(frac_bar(pal, phase, st, *num, *den, 12.0, 5.0))
                .padding([9, 8])
                .width(Fill),
        );
    }
    col.into()
}

/// 라이브러리 뷰 초기 로딩 스켈레톤(문서 3행 카드 + 미디어 4열 정사각 그리드 8타일).
pub(crate) fn library(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_chip = pal.bg_chip;

    let mut docs = column![bar(pal, phase, 0.0, Length::Fixed(52.0), 15.0, 4.0)].spacing(8);
    for (i, (title_w, sub_w)) in [(220.0, 340.0), (185.0, 290.0), (245.0, 310.0)]
        .iter()
        .enumerate()
    {
        let st = 0.04 + i as f32 * 0.055;
        let card = container(
            row![
                bar(pal, phase, st, Length::Fixed(20.0), 20.0, 6.0),
                column![
                    bar(pal, phase, st + 0.02, Length::Fixed(*title_w), 13.0, 4.0),
                    bar(pal, phase, st + 0.04, Length::Fixed(*sub_w), 11.0, 4.0),
                ]
                .spacing(6)
                .width(Fill),
            ]
            .spacing(12)
            .align_y(Alignment::Center),
        )
        .padding([13, 16])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 14.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });
        docs = docs.push(card);
    }

    let mut media = column![bar(pal, phase, 0.22, Length::Fixed(58.0), 15.0, 4.0)].spacing(10);
    for row_idx in 0..2 {
        let mut r = row![].spacing(6).width(Fill);
        for col_idx in 0..4 {
            let st = 0.25 + (row_idx * 4 + col_idx) as f32 * 0.04;
            r = r.push(image_tile(pal, phase, st, 164.0, 12.0));
        }
        media = media.push(r);
    }

    column![docs, media].spacing(20).width(Fill).into()
}

/// 개별 미디어·이미지 스튜디오 썸네일 타일 로딩 쉬머 블록.
pub(crate) fn image_tile(
    pal: &AppTheme,
    phase: f32,
    stagger: f32,
    height: f32,
    radius: f32,
) -> Element<'static, Message> {
    let bg = shimmer_bg(pal, phase, stagger);
    container(space::horizontal())
        .width(Fill)
        .height(Length::Fixed(height))
        .style(move |_| container::Style {
            background: Some(bg),
            border: Border {
                radius: radius.into(),
                ..Border::default()
            },
            ..container::Style::default()
        })
        .into()
}

/// 마크다운/채팅 생성 이미지 카드 로딩 쉬머 + 중앙 미니 스피너.
pub(crate) fn markdown_image<'a>(
    pal: &AppTheme,
    phase: f32,
    label: &'a str,
) -> Element<'a, Message> {
    let bg = shimmer_bg(pal, phase, 0.0);
    let badge_bg = if pal.is_dark {
        Color::from_rgba(0.0, 0.0, 0.0, 0.36)
    } else {
        Color::from_rgba(1.0, 1.0, 1.0, 0.72)
    };
    let text_secondary = pal.text_secondary;
    let radius = iced::border::Radius {
        top_left: 13.0,
        top_right: 13.0,
        bottom_right: 0.0,
        bottom_left: 0.0,
    };

    let shimmer_layer = container(space::horizontal())
        .width(Fill)
        .height(Length::Fixed(180.0))
        .style(move |_| container::Style {
            background: Some(bg),
            border: Border {
                radius,
                ..Border::default()
            },
            ..container::Style::default()
        });

    let pill = container(inline(pal, phase, label, 12.5, text_secondary))
        .padding([7, 14])
        .style(move |_| container::Style {
            background: Some(Background::Color(badge_bg)),
            border: Border {
                radius: 16.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

    stack![
        shimmer_layer,
        container(pill)
            .width(Fill)
            .height(Length::Fixed(180.0))
            .center(Fill),
    ]
    .width(Fill)
    .height(Length::Fixed(180.0))
    .into()
}

/// 예약 작업(활성/추천) 그룹 카드 스켈레톤.
pub(crate) fn schedules_list(
    pal: &AppTheme,
    phase: f32,
    rows: usize,
    base_stagger: f32,
) -> Element<'static, Message> {
    let bg_composer = pal.bg_composer;
    let border_subtle = pal.border_subtle;

    let mut rows_col = column![].spacing(0);
    for i in 0..rows {
        if i > 0 {
            rows_col = rows_col.push(thin_divider(border_subtle));
        }
        let st = base_stagger + i as f32 * 0.06;
        let title_w = 170.0 + ((i * 47) % 90) as f32;
        let desc_w = 240.0 + ((i * 59) % 120) as f32;
        rows_col = rows_col.push(
            container(
                row![
                    column![
                        bar(pal, phase, st, Length::Fixed(title_w), 13.5, 4.0),
                        bar(pal, phase, st + 0.03, Length::Fixed(desc_w), 11.0, 4.0),
                    ]
                    .spacing(7)
                    .width(Fill),
                    bar(pal, phase, st + 0.05, Length::Fixed(72.0), 26.0, 10.0),
                ]
                .spacing(12)
                .align_y(Alignment::Center),
            )
            .padding([15, 18])
            .width(Fill),
        );
    }

    container(rows_col)
        .width(Fill)
        .style(move |_| group_card_style(bg_composer, border_subtle))
        .into()
}

/// 노트북 3열 대형 카드 그리드 스켈레톤(6카드).
pub(crate) fn notebooks_grid(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_composer = pal.bg_composer;
    let border_subtle = pal.border_subtle;

    let mut grid = column![].spacing(14);
    for r_idx in 0..2 {
        let mut r = row![].spacing(14).width(Fill);
        for c_idx in 0..3 {
            let i = r_idx * 3 + c_idx;
            let st = i as f32 * 0.055;
            let title_w = 110.0 + ((i * 31) % 60) as f32;
            let card = container(
                column![
                    row![
                        bar(pal, phase, st, Length::Fixed(38.0), 38.0, 12.0),
                        space::horizontal(),
                        bar(pal, phase, st + 0.02, Length::Fixed(42.0), 18.0, 8.0),
                    ]
                    .align_y(Alignment::Center),
                    space::vertical(),
                    bar(pal, phase, st + 0.04, Length::Fixed(title_w), 14.0, 4.0),
                    bar(pal, phase, st + 0.06, Length::Fixed(74.0), 11.0, 4.0),
                ]
                .spacing(7)
                .height(Fill),
            )
            .padding(18)
            .width(Fill)
            .height(Length::Fixed(146.0))
            .style(move |_| group_card_style(bg_composer, border_subtle));
            r = r.push(card);
        }
        grid = grid.push(r);
    }
    grid.into()
}

/// Gems 허브 2열 카드 그리드 스켈레톤(6카드).
pub(crate) fn gems_grid(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_composer = pal.bg_composer;
    let border_subtle = pal.border_subtle;

    let mut grid = column![].spacing(12);
    for r_idx in 0..3 {
        let mut r = row![].spacing(12).width(Fill);
        for c_idx in 0..2 {
            let i = r_idx * 2 + c_idx;
            let st = i as f32 * 0.055;
            let title_w = 120.0 + ((i * 37) % 70) as f32;
            let card = container(
                column![
                    row![
                        bar(pal, phase, st, Length::Fixed(34.0), 34.0, 10.0),
                        space::horizontal(),
                        bar(pal, phase, st + 0.02, Length::Fixed(64.0), 18.0, 9.0),
                    ]
                    .align_y(Alignment::Center),
                    bar(pal, phase, st + 0.03, Length::Fixed(title_w), 14.5, 4.0),
                    frac_bar(pal, phase, st + 0.05, 10, 10, 11.5, 4.0),
                    frac_bar(pal, phase, st + 0.07, 7, 10, 11.5, 4.0),
                ]
                .spacing(9),
            )
            .padding(16)
            .width(Fill)
            .style(move |_| card_style(bg_composer, border_subtle));
            r = r.push(card);
        }
        grid = grid.push(r);
    }
    grid.into()
}

/// 개별 Gem 랜딩 페이지 로딩 스켈레톤.
pub(crate) fn gem_landing(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_composer = pal.bg_composer;
    let border_subtle = pal.border_subtle;

    let header = column![
        row![
            circle(pal, phase, 0.0, 26.0),
            bar(pal, phase, 0.02, Length::Fixed(180.0), 22.0, 6.0),
        ]
        .spacing(10)
        .align_y(Alignment::Center),
        frac_bar(pal, phase, 0.05, 8, 10, 13.0, 4.0),
    ]
    .spacing(10);

    let mut starters = column![].spacing(10);
    for (i, num) in [9u16, 7, 8].iter().enumerate() {
        let st = 0.09 + i as f32 * 0.05;
        starters = starters.push(
            container(frac_bar(pal, phase, st, *num, 10, 13.0, 4.0))
                .padding([15, 18])
                .width(Fill)
                .style(move |_| card_style(bg_composer, border_subtle)),
        );
    }

    column![header, starters].spacing(20).width(Fill).into()
}

/// 사용량 한도 페이지 그룹 카드 내부 스켈레톤(2개 버킷).
pub(crate) fn usage_limits(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let border_subtle = pal.border_subtle;
    let mut rows_col = column![].spacing(0);
    for (i, label_w) in [112.0, 136.0].iter().enumerate() {
        if i > 0 {
            rows_col = rows_col.push(thin_divider(border_subtle));
        }
        let st = i as f32 * 0.09;
        rows_col = rows_col.push(
            container(
                column![
                    row![
                        bar(pal, phase, st, Length::Fixed(*label_w), 14.0, 4.0),
                        space::horizontal(),
                        bar(pal, phase, st + 0.03, Length::Fixed(64.0), 13.0, 4.0),
                    ]
                    .align_y(Alignment::Center),
                    bar(pal, phase, st + 0.05, Fill, 8.0, 4.0),
                    bar(pal, phase, st + 0.08, Length::Fixed(164.0), 11.5, 4.0),
                ]
                .spacing(10),
            )
            .padding([18, 20])
            .width(Fill),
        );
    }
    rows_col.into()
}

/// 설정 모달 사용량 카드 내부 컴팩트 스켈레톤(2개 버킷).
pub(crate) fn usage_card_compact(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let mut col = column![].spacing(10);
    for (i, label_w) in [92.0, 114.0].iter().enumerate() {
        let st = i as f32 * 0.09;
        col = col.push(
            column![
                row![
                    bar(pal, phase, st, Length::Fixed(*label_w), 12.0, 4.0),
                    space::horizontal(),
                    bar(pal, phase, st + 0.03, Length::Fixed(52.0), 11.0, 4.0),
                ]
                .align_y(Alignment::Center),
                bar(pal, phase, st + 0.05, Fill, 6.0, 3.0),
                bar(pal, phase, st + 0.08, Length::Fixed(130.0), 10.0, 4.0),
            ]
            .spacing(6),
        );
    }
    col.into()
}

/// 서버 스킬 목록 스켈레톤(설정 모달 및 맞춤설정 스킬 탭 공용, 3행).
pub(crate) fn skills_list(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let bg_composer = pal.bg_composer;
    let border_subtle = pal.border_subtle;

    let mut col = column![].spacing(8);
    for (i, (title_w, desc_num)) in [(140.0, 8u16), (175.0, 9), (125.0, 7)].iter().enumerate() {
        let st = i as f32 * 0.07;
        col = col.push(
            container(
                row![
                    column![
                        bar(pal, phase, st, Length::Fixed(*title_w), 13.0, 4.0),
                        frac_bar(pal, phase, st + 0.03, *desc_num, 10, 11.0, 4.0),
                    ]
                    .spacing(6)
                    .width(Fill),
                    bar(pal, phase, st + 0.05, Length::Fixed(44.0), 22.0, 11.0),
                ]
                .spacing(12)
                .align_y(Alignment::Center),
            )
            .padding([10, 12])
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_composer)),
                border: Border {
                    radius: 11.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..container::Style::default()
            }),
        );
    }
    col.into()
}

/// 검색 모달 서버 본문 검색 결과 스켈레톤(3행).
pub(crate) fn search_hits(pal: &AppTheme, phase: f32) -> Element<'static, Message> {
    let mut col = column![].spacing(6);
    for (i, (title_w, snip_num)) in [(180.0, 9u16), (220.0, 7), (155.0, 8)].iter().enumerate() {
        let st = i as f32 * 0.07;
        col = col.push(
            container(
                column![
                    bar(pal, phase, st, Length::Fixed(*title_w), 13.0, 4.0),
                    frac_bar(pal, phase, st + 0.03, *snip_num, 10, 11.0, 4.0),
                ]
                .spacing(6),
            )
            .padding([9, 12])
            .width(Fill),
        );
    }
    col.into()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn lum(c: Color) -> f32 {
        0.2126 * c.r + 0.7152 * c.g + 0.0722 * c.b
    }

    #[test]
    fn 쉬머_팔레트는_라이트와_다크_모드에서_배경과_충분한_대비를_가짐() {
        for is_dark in [false, true] {
            let pal = AppTheme::fallback(is_dark);
            let (base, hi) = shimmer_palette(&pal);
            let diff_base_hi = (lum(hi) - lum(base)).abs();
            assert!(
                diff_base_hi >= 0.06,
                "is_dark={is_dark}: base와 hi 명도 차이({diff_base_hi:.3})가 충분해야 함"
            );
            // 라이트 모드에서는 카드(#fff) 위에서도 base가 구분되어야 하고,
            // 다크 모드에서는 캔버스(#131314) 위에서 base가 밝게 구분되어야 함
            let surface = if is_dark { pal.bg_canvas } else { pal.bg_composer };
            let diff_surface = (lum(base) - lum(surface)).abs();
            assert!(
                diff_surface >= 0.05,
                "is_dark={is_dark}: surface와 base 명도 차이({diff_surface:.3})가 충분해야 함"
            );
        }
    }

    #[test]
    fn 모든_스켈레톤과_미니스피너가_라이트_다크_임의위상에서_패닉없이_빌드됨() {
        for is_dark in [false, true] {
            let pal = AppTheme::fallback(is_dark);
            for phase in [0.0, STATIC_PHASE, 0.75, 1.0, -0.25] {
                let _ = top_bar(&pal, phase);
                let _ = spinner(&pal, phase, 5.0);
                let _ = spinner_colored(&pal, pal.accent_fg, phase, 4.5);
                let _ = inline(&pal, phase, "불러오는 중...", 13.0, pal.text_secondary);
                let _ = inline_button(&pal, phase, "처리 중...", 12.5, pal.accent);
                let _ = chat_history(&pal, phase);
                let _ = sidebar_conversations(&pal, phase);
                let _ = library(&pal, phase);
                let _ = image_tile(&pal, phase, 0.1, 164.0, 12.0);
                let _ = markdown_image(&pal, phase, "이미지 불러오는 중...");
                let _ = schedules_list(&pal, phase, 3, 0.0);
                let _ = notebooks_grid(&pal, phase);
                let _ = gems_grid(&pal, phase);
                let _ = gem_landing(&pal, phase);
                let _ = usage_limits(&pal, phase);
                let _ = usage_card_compact(&pal, phase);
                let _ = skills_list(&pal, phase);
                let _ = search_hits(&pal, phase);
            }
        }
    }
}
