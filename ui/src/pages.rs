use crate::i18n::{Locale, pick, t};
use crate::icons::Icon;
use crate::theme::{font_medium, font_regular, font_semibold, mix};
use crate::{
    ActiveSection, App, CONTENT_MAX_WIDTH, FEATURE_MODE_FLASHCARDS, FEATURE_MODE_GUIDED_LEARNING,
    FEATURE_MODE_QUIZ, Message, WELCOME_MAX_WIDTH, card_style, ghost_btn_style,
    truncate_single_line,
};
use iced::widget::{button, column, container, image, row, space, stack, text, text_editor, text_input};
use iced::{
    Alignment, Background, Border, Color, ContentFit, Element, Fill, Length, Padding, Shadow, Vector,
};

fn thin_divider<'a>(color: Color) -> Element<'a, Message> {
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

impl App {
    /// 라이브러리 뷰 (공식 앱 1:1): 상단 `문서` 1줄 카드 리스트 + 하단 `미디어` 4열 정사각 썸네일 그리드.
    pub(crate) fn view_library(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let bg_thought = pal.bg_thought;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        let filter_pill = |code: &'static str, label: &'static str| {
            let active = self.library_filter == code;
            button(
                text(label)
                    .size(12.5)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { accent } else { text_primary }),
            )
            .on_press(Message::SetLibraryFilter(code.into()))
            .padding([5, 13])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        accent_soft
                    } else if hovered {
                        bg_hover
                    } else {
                        bg_chip
                    })),
                    text_color: if active { accent } else { text_primary },
                    border: Border {
                        radius: 16.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            })
        };

        let header = row![
            text(t(loc, "라이브러리"))
                .size(26)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            filter_pill("all", t(loc, "전체")),
            filter_pill("document", t(loc, "문서")),
            filter_pill("image", t(loc, "미디어")),
            filter_pill("file", t(loc, "로컬 파일")),
            button(container(Icon::Refresh.view(15.0, text_secondary)).center(Fill))
                .on_press(Message::SwitchSection(ActiveSection::Library))
                .padding(0)
                .width(Length::Fixed(30.0))
                .height(Length::Fixed(30.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 15.0)),
        ]
        .spacing(6)
        .align_y(Alignment::Center);

        let docs: Vec<_> = self
            .library_items
            .iter()
            .filter(|it| it.kind == "document")
            .collect();
        let media: Vec<_> = self
            .library_items
            .iter()
            .filter(|it| it.kind == "image" || it.kind == "video" || it.kind == "audio")
            .collect();
        let local_files: Vec<_> = self
            .library_items
            .iter()
            .filter(|it| !it.is_remote)
            .collect();

        let mut body = column![header].spacing(20);

        let show_docs = matches!(self.library_filter.as_str(), "all" | "document");
        let show_media = matches!(self.library_filter.as_str(), "all" | "image");
        let show_files = self.library_filter == "file";

        if self.library_items.is_empty() {
            if self.library_loading {
                body = body.push(crate::loading::library(pal, self.loading_phase));
                return self.wrap_section_page(body);
            }
            body = body.push(
                container(
                    column![
                        Icon::Library.view(28.0, text_muted),
                        text(t(loc, "표시할 라이브러리 항목이 없습니다"))
                            .size(15)
                            .font(font_medium())
                            .color(text_primary),
                        text(t(
                            loc,
                            "Canvas 문서나 이미지를 생성하거나 파일을 첨부하면 이곳에 표시됩니다.",
                        ))
                        .size(13)
                        .color(text_secondary),
                    ]
                    .spacing(8)
                    .align_x(Alignment::Center),
                )
                .padding(40)
                .width(Fill)
                .center_x(Fill)
                .style(move |_| card_style(bg_composer, border_subtle)),
            );
            return self.wrap_section_page(body);
        }

        // 1. 문서 섹션 (공식 앱 1:1 — 1줄형 둥근 회색 카드)
        if show_docs && !docs.is_empty() {
            let doc_limit = if self.library_filter == "all" { 4 } else { docs.len() };
            let mut doc_hdr = row![
                text(t(loc, "문서"))
                    .size(15.5)
                    .font(font_semibold())
                    .color(text_strong),
                space::horizontal(),
            ]
            .align_y(Alignment::Center);
            if self.library_filter == "all" && docs.len() > 3 {
                doc_hdr = doc_hdr.push(
                    button(container(Icon::ChevronRight.view(15.0, text_primary)).center(Fill))
                        .on_press(Message::SetLibraryFilter("document".into()))
                        .padding(0)
                        .width(Length::Fixed(30.0))
                        .height(Length::Fixed(30.0))
                        .style(move |_, status| {
                            let h = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if h { bg_hover } else { bg_chip })),
                                text_color: text_primary,
                                border: Border {
                                    radius: 15.0.into(),
                                    ..Border::default()
                                },
                                ..button::Style::default()
                            }
                        }),
                );
            }
            let mut doc_col = column![doc_hdr].spacing(8);
            for it in docs.iter().take(doc_limit) {
                let display_title = t(loc, &it.title);
                let sub = if !it.preview.is_empty() {
                    truncate_single_line(&it.preview, 72)
                } else if !it.content_preview.is_empty() {
                    truncate_single_line(&it.content_preview, 72)
                } else {
                    t(loc, "Canvas 문서").to_string()
                };
                let row_el = row![
                    Icon::Canvas.view(17.0, text_secondary),
                    column![
                        text(truncate_single_line(display_title, 56))
                            .size(14)
                            .font(font_medium())
                            .color(text_strong),
                        text(sub).size(12).color(text_secondary),
                    ]
                    .spacing(2)
                    .width(Fill),
                ]
                .spacing(12)
                .align_y(Alignment::Center);

                let btn = button(row_el)
                    .on_press_maybe((!it.conversation_id.is_empty()).then(|| {
                        Message::SelectConversation(it.conversation_id.clone(), it.title.clone())
                    }))
                    .padding([13, 16])
                    .width(Fill)
                    .style(move |_, status| {
                        let h = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if h { bg_hover } else { bg_chip })),
                            text_color: text_primary,
                            border: Border {
                                radius: 14.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    });
                doc_col = doc_col.push(btn);
            }
            body = body.push(doc_col);
        }

        // 2. 미디어 섹션 (공식 앱 1:1 — 4열 정사각 둥근 썸네일 그리드)
        if show_media && !media.is_empty() {
            let mut media_col = column![
                text(t(loc, "미디어"))
                    .size(15.5)
                    .font(font_semibold())
                    .color(text_strong),
            ]
            .spacing(10);

            for (chunk_idx, chunk) in media.chunks(4).enumerate() {
                let mut r = row![].spacing(6).width(Fill);
                for (item_idx, it) in chunk.iter().enumerate() {
                    let tile_stagger = ((chunk_idx * 4 + item_idx) % 8) as f32 * 0.04;
                    let thumb: Element<'_, Message> = if let Some(h) =
                        self.library_image_cache.get(&it.id)
                    {
                        image(h.clone())
                            .width(Fill)
                            .height(Length::Fixed(164.0))
                            .content_fit(ContentFit::Cover)
                            .into()
                    } else if self.failed_image_keys.contains(&it.id) {
                        container(
                            column![
                                Icon::Image.view(20.0, text_muted),
                                button(text(t(loc, "다시 시도")).size(11).color(accent))
                                    .on_press(Message::RetryImageLoad(
                                        it.id.clone(),
                                        it.url.clone(),
                                    ))
                                    .padding([3, 8])
                                    .style(move |_, status| {
                                        ghost_btn_style(status, bg_hover, accent, 8.0)
                                    }),
                            ]
                            .spacing(6)
                            .align_x(Alignment::Center),
                        )
                        .width(Fill)
                        .height(Length::Fixed(164.0))
                        .center(Fill)
                        .into()
                    } else if self.inflight_image_keys.contains(&it.id) {
                        crate::loading::image_tile(pal, self.loading_phase, tile_stagger, 164.0, 0.0)
                    } else {
                        container(
                            column![
                                if it.kind == "video" {
                                    Icon::Video.view(22.0, text_muted)
                                } else {
                                    Icon::Image.view(22.0, text_muted)
                                },
                                text(truncate_single_line(t(loc, &it.title), 14))
                                    .size(11)
                                    .color(text_muted),
                            ]
                            .spacing(6)
                            .align_x(Alignment::Center),
                        )
                        .width(Fill)
                        .height(Length::Fixed(164.0))
                        .center(Fill)
                        .into()
                    };

                    let tile_inner: Element<'_, Message> = if it.kind == "video" {
                        let badge = container(
                            container(Icon::Video.view(13.0, Color::WHITE))
                                .padding(6)
                                .style(|_| container::Style {
                                    background: Some(Background::Color(Color::from_rgba(
                                        0.0, 0.0, 0.0, 0.55,
                                    ))),
                                    border: Border {
                                        radius: 14.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                        )
                        .width(Fill)
                        .height(Fill)
                        .align_x(Alignment::Start)
                        .align_y(Alignment::End)
                        .padding(8);
                        stack![thumb, badge].width(Fill).height(Length::Fixed(164.0)).into()
                    } else {
                        thumb
                    };

                    let tile = container(tile_inner)
                        .clip(true)
                        .width(Fill)
                        .height(Length::Fixed(164.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_thought)),
                            border: Border {
                                radius: 12.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        });

                    let tile_btn = button(tile)
                        .on_press_maybe((!it.conversation_id.is_empty()).then(|| {
                            Message::SelectConversation(
                                it.conversation_id.clone(),
                                it.title.clone(),
                            )
                        }))
                        .padding(0)
                        .width(Fill)
                        .style(|_, _| button::Style::default());
                    r = r.push(tile_btn);
                }
                for _ in chunk.len()..4 {
                    r = r.push(space::horizontal().width(Fill));
                }
                media_col = media_col.push(r);
            }
            body = body.push(media_col);
        }

        // 3. 로컬 파일 필터 뷰
        if show_files {
            if local_files.is_empty() {
                body = body.push(
                    container(
                        text(t(loc, "표시할 라이브러리 항목이 없습니다"))
                            .size(13.5)
                            .color(text_secondary),
                    )
                    .padding(28)
                    .width(Fill)
                    .center_x(Fill)
                    .style(move |_| card_style(bg_composer, border_subtle)),
                );
            } else {
                let mut f_col = column![].spacing(8);
                for it in local_files {
                    f_col = f_col.push(
                        container(
                            row![
                                Icon::AttachFile.view(16.0, text_secondary),
                                text(truncate_single_line(t(loc, &it.title), 44))
                                    .size(13.5)
                                    .font(font_medium())
                                    .color(text_strong)
                                    .width(Fill),
                                button(text(t(loc, "채팅에 첨부")).size(12).color(accent))
                                    .on_press(Message::AttachLibraryPath(it.path.clone()))
                                    .padding([5, 11])
                                    .style(move |_, status| {
                                        ghost_btn_style(status, accent_soft, accent, 10.0)
                                    }),
                            ]
                            .spacing(10)
                            .align_y(Alignment::Center),
                        )
                        .padding([11, 14])
                        .width(Fill)
                        .style(move |_| card_style(bg_composer, border_subtle)),
                    );
                }
                body = body.push(f_col);
            }
        }

        self.wrap_section_page(body)
    }

    /// 이미지 스튜디오 뷰 (공식 앱 1:1): 중앙 헤더 + 둥근 컴포저 + 2분할 비율/형식 필 + 템플릿 5카드.
    pub(crate) fn view_images(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let is_dark = pal.is_dark;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let bg_thought = pal.bg_thought;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        let header = column![
            container(Icon::Image.view(24.0, accent))
                .width(Length::Fixed(44.0))
                .height(Length::Fixed(44.0))
                .center(Length::Fixed(44.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent_soft)),
                    border: Border {
                        radius: 14.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            text(t(loc, "이미지 만들기"))
                .size(28)
                .font(font_semibold())
                .color(text_strong),
            text(t(
                loc,
                "템플릿을 사용해 보거나 채팅으로 아이디어를 설명하세요. Nano Banana 모델로 만듭니다.",
            ))
            .size(13)
            .color(text_secondary),
        ]
        .spacing(8)
        .align_x(Alignment::Center);

        let prompt_in = text_input(t(loc, "이미지를 설명하세요"), &self.image_prompt_draft)
            .on_input(Message::ImagePromptChanged)
            .on_submit(Message::GenerateImagePrompt)
            .size(14.5)
            .padding([8, 6])
            .style(move |_, _| text_input::Style {
                background: Background::Color(Color::TRANSPARENT),
                border: Border::default(),
                icon: text_muted,
                placeholder: text_muted,
                value: text_primary,
                selection: accent_soft,
            });

        let model_label = self
            .selected_model()
            .map(|m| m.pill_label().to_string())
            .unwrap_or_else(|| t(loc, "자동 모드").into());

        let send_bg = mix(bg_composer, accent, if is_dark { 0.30 } else { 0.22 });
        let send_bg_hover = mix(bg_composer, accent, if is_dark { 0.42 } else { 0.34 });

        let middle_bar = row![
            button(container(Icon::Plus.view(18.0, text_primary)).center(Fill))
                .on_press(Message::OpenFilePicker)
                .padding(0)
                .width(Length::Fixed(32.0))
                .height(Length::Fixed(32.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 16.0)),
            container(
                row![
                    Icon::Image.view(14.0, text_primary),
                    text(pick(loc, "이미지", "Image", "画像", "图片"))
                        .size(12.5)
                        .font(font_medium())
                        .color(text_primary),
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .padding([6, 12])
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_chip)),
                border: Border {
                    radius: 16.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            }),
            space::horizontal(),
            text(model_label).size(12.5).font(font_medium()).color(text_secondary),
            button(container(Icon::ArrowUp.view(16.0, text_strong)).center(Fill))
                .on_press(Message::GenerateImagePrompt)
                .padding(0)
                .width(Length::Fixed(34.0))
                .height(Length::Fixed(34.0))
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if h { send_bg_hover } else { send_bg })),
                        text_color: text_strong,
                        border: Border {
                            radius: 17.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        // 공식 2분할 필 버튼: [ 가로세로 비율: 1:1 ⌄ ] [ 형식: 도시락 ⌄ ]
        let pill_btn = |label: String, active: bool, msg: Message| {
            button(
                row![
                    space::horizontal(),
                    text(label)
                        .size(12.5)
                        .font(font_medium())
                        .color(if active { accent } else { text_primary }),
                    if active {
                        Icon::ChevronUp.view(14.0, accent)
                    } else {
                        Icon::ChevronDown.view(14.0, text_secondary)
                    },
                    space::horizontal(),
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .on_press(msg)
            .padding([8, 12])
            .width(Fill)
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        accent_soft
                    } else if h {
                        bg_hover
                    } else {
                        Color::TRANSPARENT
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 18.0.into(),
                        width: 1.0,
                        color: if active { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            })
        };

        let aspect_label = format!("{}: {}", t(loc, "가로세로 비율"), self.image_aspect);
        let style_label = format!("{}: {}", t(loc, "형식"), t(loc, &self.image_style));
        let split_pills = row![
            pill_btn(aspect_label, self.image_aspect_open, Message::ToggleImageAspectMenu),
            pill_btn(style_label, self.image_style_open, Message::ToggleImageStyleMenu),
        ]
        .spacing(8)
        .width(Fill);

        let mut composer_col = column![prompt_in, middle_bar, split_pills].spacing(10);

        if self.image_aspect_open {
            let mut opts = row![].spacing(6).align_y(Alignment::Center);
            for a in ["1:1", "16:9", "9:16", "4:3"] {
                let active = self.image_aspect == a;
                opts = opts.push(
                    button(
                        text(a)
                            .size(12)
                            .font(if active { font_medium() } else { font_regular() })
                            .color(if active { accent } else { text_primary }),
                    )
                    .on_press(Message::SetImageAspect(a.into()))
                    .padding([5, 12])
                    .style(move |_, status| {
                        let h = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if active {
                                accent_soft
                            } else if h {
                                bg_hover
                            } else {
                                bg_chip
                            })),
                            text_color: text_primary,
                            border: Border {
                                radius: 14.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    }),
                );
            }
            composer_col = composer_col.push(opts);
        }

        if self.image_style_open {
            let mut opts = row![].spacing(6).align_y(Alignment::Center);
            for s in ["도시락", "파스텔", "피어난 꽃", "페인트", "점토"] {
                let active = self.image_style == s;
                opts = opts.push(
                    button(
                        text(t(loc, s))
                            .size(12)
                            .font(if active { font_medium() } else { font_regular() })
                            .color(if active { accent } else { text_primary }),
                    )
                    .on_press(Message::SetImageStyle(s.into()))
                    .padding([5, 11])
                    .style(move |_, status| {
                        let h = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if active {
                                accent_soft
                            } else if h {
                                bg_hover
                            } else {
                                bg_chip
                            })),
                            text_color: text_primary,
                            border: Border {
                                radius: 14.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    }),
                );
            }
            composer_col = composer_col.push(opts);
        }

        let shadow_alpha = if is_dark { 0.34 } else { 0.07 };
        let studio_card = container(composer_col)
            .padding(Padding {
                top: 14.0,
                right: 16.0,
                bottom: 14.0,
                left: 16.0,
            })
            .max_width(WELCOME_MAX_WIDTH)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_composer)),
                border: Border {
                    radius: 24.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                    offset: Vector::new(0.0, 4.0),
                    blur_radius: 20.0,
                },
                ..container::Style::default()
            });

        // 하단 템플릿 5카드 (공식 라운드 썸네일 행)
        let templates = [
            ("도시락", Color::from_rgb(0.95, 0.80, 0.46)),
            ("파스텔", Color::from_rgb(0.86, 0.76, 0.96)),
            ("피어난 꽃", Color::from_rgb(0.96, 0.74, 0.80)),
            ("페인트", Color::from_rgb(0.56, 0.78, 0.95)),
            ("점토", Color::from_rgb(0.64, 0.86, 0.74)),
        ];

        let mut tpl_row = row![].spacing(10).width(Fill);
        for (style_name, swatch) in templates {
            let active = self.image_style == style_name;
            tpl_row = tpl_row.push(
                button(
                    column![
                        container(
                            container(Icon::Sparkle.view(20.0, Color::from_rgba(1.0, 1.0, 1.0, 0.92)))
                                .center(Fill),
                        )
                        .width(Fill)
                        .height(Length::Fixed(86.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(swatch)),
                            border: Border {
                                radius: 14.0.into(),
                                width: if active { 2.0 } else { 0.0 },
                                color: accent,
                            },
                            ..container::Style::default()
                        }),
                        text(t(loc, style_name))
                            .size(12.5)
                            .font(if active { font_semibold() } else { font_medium() })
                            .color(if active { accent } else { text_primary }),
                    ]
                    .spacing(6)
                    .align_x(Alignment::Center),
                )
                .on_press(Message::SetImageStyle(style_name.into()))
                .padding(4)
                .width(Fill)
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 16.0)),
            );
        }

        // 최근 생성된 서버 이미지 4열 썸네일
        let recent_imgs: Vec<_> = self
            .library_items
            .iter()
            .filter(|it| it.kind == "image")
            .take(8)
            .collect();

        let mut page = column![
            space::vertical().height(Length::Fixed(18.0)),
            header,
            studio_card,
            container(tpl_row).max_width(WELCOME_MAX_WIDTH).width(Fill),
        ]
        .spacing(20)
        .align_x(Alignment::Center)
        .width(Fill);

        if !recent_imgs.is_empty() {
            let mut recent_col = column![
                text(t(loc, "최근 생성한 이미지"))
                    .size(14.5)
                    .font(font_semibold())
                    .color(text_strong),
            ]
            .spacing(10)
            .width(Fill);

            for (chunk_idx, chunk) in recent_imgs.chunks(4).enumerate() {
                let mut r = row![].spacing(8).width(Fill);
                for (item_idx, it) in chunk.iter().enumerate() {
                    let tile_stagger = ((chunk_idx * 4 + item_idx) % 8) as f32 * 0.04;
                    let preview_el: Element<'_, Message> = if let Some(h) =
                        self.library_image_cache.get(&it.id)
                    {
                        image(h.clone())
                            .width(Fill)
                            .height(Length::Fixed(130.0))
                            .content_fit(ContentFit::Cover)
                            .into()
                    } else if self.failed_image_keys.contains(&it.id) {
                        container(
                            button(text(t(loc, "다시 시도")).size(11.5).color(accent))
                                .on_press(Message::RetryImageLoad(it.id.clone(), it.url.clone()))
                                .padding([4, 9])
                                .style(move |_, status| {
                                    ghost_btn_style(status, bg_hover, accent, 8.0)
                                }),
                        )
                        .width(Fill)
                        .height(Length::Fixed(130.0))
                        .center(Fill)
                        .into()
                    } else if self.inflight_image_keys.contains(&it.id) {
                        crate::loading::image_tile(pal, self.loading_phase, tile_stagger, 130.0, 0.0)
                    } else {
                        container(Icon::Image.view(20.0, text_muted))
                            .width(Fill)
                            .height(Length::Fixed(130.0))
                            .center(Fill)
                            .into()
                    };
                    let tile = container(preview_el)
                        .clip(true)
                        .width(Fill)
                        .height(Length::Fixed(130.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_thought)),
                            border: Border {
                                radius: 12.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        });
                    r = r.push(
                        button(tile)
                            .on_press_maybe((!it.conversation_id.is_empty()).then(|| {
                                Message::SelectConversation(
                                    it.conversation_id.clone(),
                                    it.title.clone(),
                                )
                            }))
                            .padding(0)
                            .width(Fill)
                            .style(|_, _| button::Style::default()),
                    );
                }
                for _ in chunk.len()..4 {
                    r = r.push(space::horizontal().width(Fill));
                }
                recent_col = recent_col.push(r);
            }
            page = page.push(
                container(recent_col)
                    .max_width(CONTENT_MAX_WIDTH)
                    .width(Fill),
            );
        }

        self.wrap_section_page(page)
    }

    /// 예약 작업 뷰 (공식 앱 1:1): `예약` + 우측 필터 필 + 단일 둥근 입력바 + `활성`/`추천` 그룹 카드.
    pub(crate) fn view_schedules(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let is_dark = pal.is_dark;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let danger = pal.danger;

        let next_filter = match self.sched_filter.as_str() {
            "all" => "active",
            "active" => "paused",
            _ => "all",
        };
        let filter_label = match self.sched_filter.as_str() {
            "active" => t(loc, "활성"),
            "paused" => t(loc, "일시중지"),
            _ => t(loc, "전체"),
        };
        let filter_active = self.sched_filter != "all";

        let header = row![
            text(t(loc, "예약"))
                .size(26)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            button(
                row![
                    Icon::Filter.view(14.5, if filter_active { accent } else { text_primary }),
                    text(filter_label)
                        .size(13)
                        .font(font_medium())
                        .color(if filter_active { accent } else { text_primary }),
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .on_press(Message::SetSchedFilter(next_filter.into()))
            .padding([6, 13])
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if filter_active {
                        accent_soft
                    } else if h {
                        bg_hover
                    } else {
                        bg_composer
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 16.0.into(),
                        width: 1.0,
                        color: if filter_active { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            }),
            button(container(Icon::Refresh.view(15.0, text_secondary)).center(Fill))
                .on_press(Message::SwitchSection(ActiveSection::Schedules))
                .padding(0)
                .width(Length::Fixed(32.0))
                .height(Length::Fixed(32.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 16.0)),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        // 공식 1:1 단일 둥근 흰색 필 입력창 (`태스크를 설명하세요`)
        let quick_in = text_input(t(loc, "태스크를 설명하세요"), &self.sched_prompt_draft)
            .on_input(Message::SchedPromptChanged)
            .on_submit(Message::QuickCreateSchedule)
            .size(14.5)
            .padding([10, 8])
            .style(move |_, _| text_input::Style {
                background: Background::Color(Color::TRANSPARENT),
                border: Border::default(),
                icon: text_muted,
                placeholder: text_muted,
                value: text_primary,
                selection: accent_soft,
            });

        let freq_short = match self.sched_type_draft.as_str() {
            "weekly" => t(loc, "매주"),
            "hourly" => t(loc, "매시간"),
            _ => t(loc, "매일"),
        };
        let opts_open = self.sched_options_open;
        let opts_btn = button(
            row![
                Icon::Clock.view(13.5, if opts_open { accent } else { text_secondary }),
                text(format!("{freq_short} {}", self.sched_time_draft))
                    .size(12)
                    .color(if opts_open { accent } else { text_secondary }),
            ]
            .spacing(5)
            .align_y(Alignment::Center),
        )
        .on_press(Message::ToggleSchedOptions)
        .padding([5, 10])
        .style(move |_, status| {
            let h = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if opts_open {
                    accent_soft
                } else if h {
                    bg_hover
                } else {
                    bg_chip
                })),
                text_color: text_secondary,
                border: Border {
                    radius: 14.0.into(),
                    ..Border::default()
                },
                ..button::Style::default()
            }
        });

        let add_bg = mix(bg_composer, accent, if is_dark { 0.30 } else { 0.22 });
        let add_bg_hover = mix(bg_composer, accent, if is_dark { 0.42 } else { 0.34 });
        let submit_btn = button(container(Icon::ArrowUp.view(16.0, text_strong)).center(Fill))
            .on_press(Message::CreateSchedule)
            .padding(0)
            .width(Length::Fixed(34.0))
            .height(Length::Fixed(34.0))
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if h { add_bg_hover } else { add_bg })),
                    text_color: text_strong,
                    border: Border {
                        radius: 17.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            });

        let mut create_col = column![
            row![quick_in, opts_btn, submit_btn]
                .spacing(8)
                .align_y(Alignment::Center),
        ]
        .spacing(10);

        if self.sched_options_open {
            let title_in = text_input(t(loc, "제목 (선택)"), &self.sched_title_draft)
                .on_input(Message::SchedTitleChanged)
                .size(12.5)
                .padding([6, 10])
                .width(Length::FillPortion(2))
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                });
            let time_in = text_input("HH:MM", &self.sched_time_draft)
                .on_input(Message::SchedTimeChanged)
                .size(12.5)
                .padding([6, 10])
                .width(Length::Fixed(78.0))
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                });
            let freq_btn = |code: &'static str, label: &'static str| {
                let active = self.sched_type_draft == code;
                button(
                    text(label)
                        .size(12)
                        .color(if active { accent } else { text_primary }),
                )
                .on_press(Message::SchedTypeChanged(code.into()))
                .padding([5, 10])
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if active {
                            accent_soft
                        } else if h {
                            bg_hover
                        } else {
                            bg_chip
                        })),
                        text_color: text_primary,
                        border: Border {
                            radius: 10.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                })
            };
            create_col = create_col.push(thin_divider(border_subtle)).push(
                row![
                    title_in,
                    freq_btn("daily", t(loc, "매일")),
                    freq_btn("weekly", t(loc, "매주")),
                    freq_btn("hourly", t(loc, "매시간")),
                    time_in,
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            );
        }

        let shadow_alpha = if is_dark { 0.30 } else { 0.06 };
        let create_pill = container(create_col)
            .padding(Padding {
                top: 8.0,
                right: 12.0,
                bottom: 8.0,
                left: 16.0,
            })
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_composer)),
                border: Border {
                    radius: 26.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                    offset: Vector::new(0.0, 3.0),
                    blur_radius: 14.0,
                },
                ..container::Style::default()
            });

        let visible_schedules: Vec<_> = self
            .schedules
            .iter()
            .filter(|s| match self.sched_filter.as_str() {
                "active" => s.enabled,
                "paused" => !s.enabled,
                _ => true,
            })
            .collect();

        // 공식 1:1 `활성` 단일 그룹 카드 (항목 간 1px 구분선)
        let mut active_section = column![
            text(t(loc, "활성"))
                .size(13.5)
                .font(font_medium())
                .color(text_secondary),
        ]
        .spacing(8);

        if visible_schedules.is_empty() {
            if self.schedules_loading && self.schedules.is_empty() {
                active_section = active_section.push(crate::loading::schedules_list(
                    pal,
                    self.loading_phase,
                    3,
                    0.0,
                ));
            } else {
                active_section = active_section.push(
                    container(
                        text(t(
                            loc,
                            "표시할 예약 작업이 없습니다. 아래 추천 예약을 추가하거나 직접 만들어 보세요.",
                        ))
                        .size(13)
                        .color(text_secondary),
                    )
                    .padding(20)
                    .width(Fill)
                    .style(move |_| group_card_style(bg_composer, border_subtle)),
                );
            }
        } else {
            let mut rows_col = column![].spacing(0);
            for (idx, s) in visible_schedules.iter().enumerate() {
                if idx > 0 {
                    rows_col = rows_col.push(thin_divider(border_subtle));
                }
                let schedule_label = if !s.schedule_desc.is_empty() {
                    s.schedule_desc.clone()
                } else {
                    let freq = match s.schedule_type.as_str() {
                        "weekly" => t(loc, "매주"),
                        "hourly" => t(loc, "매시간"),
                        _ => t(loc, "매일"),
                    };
                    format!("{freq} {}", s.time_of_day)
                };
                let is_running = self.running_schedule_id.as_deref() == Some(s.id.as_str());

                let run_btn_content: Element<'_, Message> = if is_running {
                    crate::loading::inline_button(
                        pal,
                        self.loading_phase,
                        t(loc, "실행 중..."),
                        12.0,
                        accent,
                    )
                } else {
                    row![
                        Icon::Play.view(12.0, accent),
                        text(t(loc, "지금 실행"))
                            .size(12)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(4)
                    .align_y(Alignment::Center)
                    .into()
                };
                let mut right_btns = row![
                    button(run_btn_content)
                        .on_press_maybe(
                            (!is_running).then_some(Message::RunScheduleNow(s.id.clone()))
                        )
                        .padding([5, 10])
                        .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 10.0)),
                ]
                .spacing(4)
                .align_y(Alignment::Center);

                if !s.last_conversation_id.is_empty() {
                    right_btns = right_btns.push(
                        button(container(Icon::ChevronRight.view(15.0, text_secondary)).center(Fill))
                            .on_press(Message::SelectConversation(
                                s.last_conversation_id.clone(),
                                s.title.clone(),
                            ))
                            .padding(0)
                            .width(Length::Fixed(28.0))
                            .height(Length::Fixed(28.0))
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_primary, 14.0)
                            }),
                    );
                }
                if !s.is_remote {
                    right_btns = right_btns.push(
                        button(
                            // 누르면 일어날 동작을 적는다. 필터에 쓰는 "일시중지" 키는 영어·중국어에서
                            // 상태("Paused")로 번역돼, 켜진 예약이 멈춘 것처럼 읽혔다.
                            text(if s.enabled {
                                pick(loc, "일시중지", "Pause", "一時停止", "暂停")
                            } else {
                                t(loc, "다시 켜기")
                            })
                            .size(11.5)
                            .color(text_secondary),
                        )
                        .on_press(Message::ToggleScheduleEnabled(s.id.clone(), !s.enabled))
                        .padding([4, 8])
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                        }),
                    );
                }
                right_btns = right_btns.push(
                    button(container(Icon::Trash.view(13.5, text_secondary)).center(Fill))
                        .on_press(Message::DeleteSchedule(s.id.clone()))
                        .padding(0)
                        .width(Length::Fixed(28.0))
                        .height(Length::Fixed(28.0))
                        .style(move |_, status| {
                            let h = matches!(status, button::Status::Hovered);
                            ghost_btn_style(
                                status,
                                bg_hover,
                                if h { danger } else { text_secondary },
                                14.0,
                            )
                        }),
                );

                rows_col = rows_col.push(
                    container(
                        row![
                            column![
                                text(t(loc, &s.title))
                                    .size(14.5)
                                    .font(font_medium())
                                    .color(text_strong),
                                text(schedule_label).size(12.5).color(text_secondary),
                            ]
                            .spacing(3)
                            .width(Fill),
                            right_btns,
                        ]
                        .spacing(12)
                        .align_y(Alignment::Center),
                    )
                    .padding([14, 18])
                    .width(Fill),
                );
            }
            active_section = active_section.push(
                container(rows_col)
                    .width(Fill)
                    .style(move |_| group_card_style(bg_composer, border_subtle)),
            );
        }

        // 공식 1:1 `추천` 단일 그룹 카드
        let mut rec_section = column![
            text(t(loc, "추천"))
                .size(13.5)
                .font(font_medium())
                .color(text_secondary),
        ]
        .spacing(8);

        if self.recommended_schedules.is_empty() {
            if self.schedules_loading {
                rec_section = rec_section.push(crate::loading::schedules_list(
                    pal,
                    self.loading_phase,
                    3,
                    0.20,
                ));
            } else {
                rec_section = rec_section.push(
                    container(
                        text(t(loc, "표시할 추천 예약이 없습니다."))
                            .size(12.5)
                            .color(text_muted),
                    )
                    .padding(18)
                    .width(Fill)
                    .style(move |_| group_card_style(bg_composer, border_subtle)),
                );
            }
        } else {
            let mut rec_rows = column![].spacing(0);
            for (idx, rec) in self.recommended_schedules.iter().enumerate() {
                if idx > 0 {
                    rec_rows = rec_rows.push(thin_divider(border_subtle));
                }
                let raw_desc = if !rec.description.is_empty() {
                    rec.description.as_str()
                } else {
                    rec.prompt.as_str()
                };
                let (rec_title, rec_desc) =
                    localize_recommended_schedule(loc, &rec.title, raw_desc);
                rec_rows = rec_rows.push(
                    container(
                        row![
                            column![
                                text(rec_title)
                                    .size(14.5)
                                    .font(font_medium())
                                    .color(text_strong),
                                text(truncate_single_line(rec_desc, 96))
                                    .size(12.5)
                                    .color(text_secondary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            ]
                            .spacing(3)
                            .width(Fill),
                            button(container(Icon::Plus.view(16.0, text_primary)).center(Fill))
                                .on_press(Message::AddRecommendedSchedule(
                                    rec.id.clone(),
                                    rec.title.clone(),
                                    rec.description.clone(),
                                    rec.prompt.clone(),
                                ))
                                .padding(0)
                                .width(Length::Fixed(34.0))
                                .height(Length::Fixed(34.0))
                                .style(move |_, status| {
                                    let h = matches!(status, button::Status::Hovered);
                                    button::Style {
                                        background: Some(Background::Color(if h {
                                            bg_hover
                                        } else {
                                            bg_chip
                                        })),
                                        text_color: text_primary,
                                        border: Border {
                                            radius: 17.0.into(),
                                            ..Border::default()
                                        },
                                        ..button::Style::default()
                                    }
                                }),
                        ]
                        .spacing(12)
                        .align_y(Alignment::Center),
                    )
                    .padding([14, 18])
                    .width(Fill),
                );
            }
            rec_section = rec_section.push(
                container(rec_rows)
                    .width(Fill)
                    .style(move |_| group_card_style(bg_composer, border_subtle)),
            );
        }

        self.wrap_section_page(
            column![header, create_pill, active_section, rec_section].spacing(20),
        )
    }

    /// 학생 허브 뷰 (공식 앱 1:1): 중앙 헤더 + 4열 비주얼 라운드 카드 + 학습 노트북 + 하단 컴포저.
    pub(crate) fn view_student(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;

        let header = column![
            Icon::School.view(28.0, text_primary),
            text(t(loc, "학습 능력을 레벨 업하세요"))
                .size(28)
                .font(font_semibold())
                .color(text_strong),
        ]
        .spacing(10)
        .align_x(Alignment::Center);

        let cards: [(Icon, &'static str, Color, u16, i32, &'static str); 4] = [
            (
                Icon::Notebook,
                "강의 계획서로 학습 노트북 만들기",
                Color::from_rgb(0.84, 0.90, 0.98),
                2,
                FEATURE_MODE_GUIDED_LEARNING,
                "강의 계획서를 바탕으로 주차별 학습 로드맵과 핵심 개념 요약표를 만들어 주세요.",
            ),
            (
                Icon::Book,
                "몰입형 탐색",
                Color::from_rgb(0.95, 0.88, 0.78),
                1,
                FEATURE_MODE_GUIDED_LEARNING,
                "새로운 주제를 단계별로 질문하며 함께 탐구하는 가이드 학습을 시작해 주세요.",
            ),
            (
                Icon::Check,
                "확인 퀴즈",
                Color::from_rgb(0.84, 0.94, 0.88),
                1,
                FEATURE_MODE_QUIZ,
                "이해도를 점검할 수 있는 확인 퀴즈 5문항을 난이도 순으로 출제해 주세요.",
            ),
            (
                Icon::Canvas,
                "플래시카드 만들기",
                Color::from_rgb(0.92, 0.86, 0.97),
                1,
                FEATURE_MODE_FLASHCARDS,
                "핵심 용어와 정의를 빠르게 암기할 수 있는 플래시카드 세트를 만들어 주세요.",
            ),
        ];

        let mut cards_row = row![].spacing(12).width(Fill);
        for (icon, title, tint, portion, fmode, prompt) in cards {
            let visual_bg = if pal.is_dark {
                mix(bg_composer, tint, 0.24)
            } else {
                tint
            };
            let visual_box = container(
                container(icon.view(28.0, accent))
                    .width(Length::Fixed(54.0))
                    .height(Length::Fixed(54.0))
                    .center(Length::Fixed(54.0))
                    .style(move |_| container::Style {
                        background: Some(Background::Color(if pal.is_dark {
                            Color::from_rgba(1.0, 1.0, 1.0, 0.08)
                        } else {
                            Color::from_rgba(1.0, 1.0, 1.0, 0.72)
                        })),
                        border: Border {
                            radius: 16.0.into(),
                            ..Border::default()
                        },
                        ..container::Style::default()
                    }),
            )
            .width(Fill)
            .height(Length::Fixed(116.0))
            .center(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(visual_bg)),
                border: Border {
                    radius: 16.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            });

            cards_row = cards_row.push(
                button(
                    column![
                        visual_box,
                        text(t(loc, title))
                            .size(13)
                            .font(font_medium())
                            .color(text_strong)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    ]
                    .spacing(8)
                    .width(Fill),
                )
                .on_press(Message::StartFeaturePrompt(fmode, t(loc, prompt).into()))
                .padding(4)
                .width(Length::FillPortion(portion))
                .height(Length::Fixed(168.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 16.0)),
            );
        }
        let cards_section = container(cards_row).width(Fill);

        // 학습 노트북 섹션
        let mut nb_row = row![
            button(
                column![
                    Icon::Plus.view(18.0, accent),
                    text(t(loc, "새 노트북"))
                        .size(13)
                        .font(font_medium())
                        .color(accent),
                ]
                .spacing(6)
                .align_x(Alignment::Center),
            )
            .on_press(Message::NewNotebook)
            .padding(16)
            .width(Length::Fixed(148.0))
            .height(Length::Fixed(88.0))
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if h { bg_hover } else { accent_soft })),
                    text_color: accent,
                    border: Border {
                        radius: 14.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            }),
        ]
        .spacing(10)
        .align_y(Alignment::Center);

        for nb in self.notebooks.iter().take(3) {
            let cnt = nb.source_count.max(nb.sources.len());
            let src_label = match loc {
                Locale::Ko => format!("출처 {cnt}개"),
                Locale::En => {
                    if cnt == 1 {
                        format!("{cnt} source")
                    } else {
                        format!("{cnt} sources")
                    }
                }
                Locale::Ja => format!("ソース {cnt}件"),
                Locale::Zh => format!("{cnt} 个来源"),
            };
            nb_row = nb_row.push(
                button(
                    column![
                        Icon::Notebook.view(16.0, text_secondary),
                        text(truncate_single_line(t(loc, &nb.title), 18))
                            .size(13)
                            .font(font_medium())
                            .color(text_strong),
                        text(src_label).size(11.5).color(text_secondary),
                    ]
                    .spacing(4),
                )
                .on_press(Message::OpenNotebook(nb.id.clone()))
                .padding(14)
                .width(Fill)
                .height(Length::Fixed(88.0))
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if h { bg_hover } else { bg_composer })),
                        text_color: text_primary,
                        border: Border {
                            radius: 14.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..button::Style::default()
                    }
                }),
            );
        }

        let nb_section = column![
            row![
                text(t(loc, "학습 노트북"))
                    .size(14.5)
                    .font(font_semibold())
                    .color(text_strong),
                space::horizontal(),
                button(text(t(loc, "모든 노트북 보기")).size(12.5).color(accent))
                    .on_press(Message::SwitchSection(ActiveSection::Notebooks))
                    .padding([4, 10])
                    .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 10.0)),
            ]
            .align_y(Alignment::Center),
            nb_row,
        ]
        .spacing(10)
        .width(Fill);

        let top_scroll = self.wrap_section_page(
            column![
                space::vertical().height(Length::Fixed(10.0)),
                container(header).center_x(Fill).width(Fill),
                cards_section,
                nb_section,
            ]
            .spacing(22)
            .width(Fill),
        );

        let composer_dock = container(
            container(self.view_composer(false))
                .max_width(CONTENT_MAX_WIDTH)
                .width(Fill),
        )
        .padding(Padding {
            top: 8.0,
            right: 24.0,
            bottom: 16.0,
            left: 24.0,
        })
        .center_x(Fill)
        .width(Fill);

        column![top_scroll, composer_dock]
            .width(Fill)
            .height(Fill)
            .into()
    }

    /// 노트북 뷰 (공식 앱 1:1): 기본은 깔끔한 3열 대형 카드 그리드만 표시하고, 선택/생성 시에만 편집기 표시.
    pub(crate) fn view_notebooks(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let accent_fg = pal.accent_fg;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let danger = pal.danger;

        let header = row![
            text(t(loc, "노트북"))
                .size(26)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            button(
                row![
                    Icon::Plus.view(14.0, accent),
                    text(t(loc, "새 노트북"))
                        .size(13)
                        .font(font_medium())
                        .color(accent),
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .on_press(Message::NewNotebook)
            .padding([8, 16])
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if h { bg_hover } else { accent_soft })),
                    text_color: accent,
                    border: Border {
                        radius: 18.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            }),
        ]
        .align_y(Alignment::Center);

        // 3열 대형 카드 그리드 (공식 앱 1:1)
        let mut grid = column![].spacing(14);
        if self.notebooks.is_empty() && self.notebooks_loading {
            grid = grid.push(crate::loading::notebooks_grid(pal, self.loading_phase));
        } else if self.notebooks.is_empty() && !self.notebook_editor_open {
            grid = grid.push(
                container(
                    text(t(loc, "표시할 노트북이 없습니다."))
                        .size(13.5)
                        .color(text_secondary),
                )
                .padding(28)
                .width(Fill)
                .center_x(Fill)
                .style(move |_| card_style(bg_composer, border_subtle)),
            );
        } else {
            for chunk in self.notebooks.chunks(3) {
            let mut r = row![].spacing(14).width(Fill);
            for nb in chunk {
                let selected = self.notebook_editor_open
                    && !self.editing_notebook.id.is_empty()
                    && self.editing_notebook.id == nb.id;
                let cnt = nb.source_count.max(nb.sources.len());
                let meta_label = match loc {
                    Locale::Ko => format!("출처 {cnt}개"),
                    Locale::En => {
                        if cnt == 1 {
                            format!("{cnt} source")
                        } else {
                            format!("{cnt} sources")
                        }
                    }
                    Locale::Ja => format!("ソース {cnt}件"),
                    Locale::Zh => format!("{cnt} 个来源"),
                };
                let badge = if nb.is_remote {
                    t(loc, "서버")
                } else {
                    t(loc, "로컬")
                };
                r = r.push(
                    button(
                        column![
                            row![
                                container(if nb.emoji.trim().is_empty() {
                                    Element::from(Icon::Notebook.view(
                                        20.0,
                                        if selected { accent } else { text_secondary },
                                    ))
                                } else {
                                    text(nb.emoji.trim()).size(19.0).into()
                                })
                                .width(Length::Fixed(38.0))
                                .height(Length::Fixed(38.0))
                                .center(Length::Fixed(38.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(if selected {
                                        accent_soft
                                    } else {
                                        bg_chip
                                    })),
                                    border: Border {
                                        radius: 12.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                                space::horizontal(),
                                container(text(badge).size(10.5).color(text_secondary))
                                    .padding([2, 8])
                                    .style(move |_| container::Style {
                                        background: Some(Background::Color(bg_chip)),
                                        border: Border {
                                            radius: 8.0.into(),
                                            ..Border::default()
                                        },
                                        ..container::Style::default()
                                    }),
                            ]
                            .align_y(Alignment::Center),
                            space::vertical(),
                            text(truncate_single_line(t(loc, &nb.title), 26))
                                .size(15)
                                .font(font_semibold())
                                .color(text_strong),
                            text(meta_label).size(12).color(text_secondary),
                        ]
                        .spacing(6)
                        .height(Fill),
                    )
                    .on_press(Message::OpenNotebook(nb.id.clone()))
                    .padding(18)
                    .width(Fill)
                    .height(Length::Fixed(146.0))
                    .style(move |_, status| {
                        let h = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if selected {
                                accent_soft
                            } else if h {
                                bg_hover
                            } else {
                                bg_composer
                            })),
                            text_color: text_primary,
                            border: Border {
                                radius: 18.0.into(),
                                width: if selected { 1.5 } else { 1.0 },
                                color: if selected { accent } else { border_subtle },
                            },
                            ..button::Style::default()
                        }
                    }),
                );
            }
                for _ in chunk.len()..3 {
                    r = r.push(space::horizontal().width(Fill));
                }
                grid = grid.push(r);
            }
        }

        let mut page = column![header].spacing(18);

        if self.notebook_editor_open {
            let title_in = text_input(t(loc, "노트북 제목"), &self.editing_notebook.title)
                .on_input(Message::NotebookTitleChanged)
                .size(14.5)
                .padding([9, 12])
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 12.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                });
            let desc_in = text_input(t(loc, "노트북 설명 (선택)"), &self.editing_notebook.description)
                .on_input(Message::NotebookDescChanged)
                .size(13)
                .padding([8, 12])
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 12.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                });

            let sources_header = match loc {
                Locale::Ko => format!(
                    "소스 파일 (서버 {}개 / 로컬 {}개)",
                    self.editing_notebook.source_count,
                    self.editing_notebook.sources.len()
                ),
                Locale::En => format!(
                    "Source files ({} cloud / {} local)",
                    self.editing_notebook.source_count,
                    self.editing_notebook.sources.len()
                ),
                Locale::Ja => format!(
                    "ソースファイル (クラウド {}件 / ローカル {}件)",
                    self.editing_notebook.source_count,
                    self.editing_notebook.sources.len()
                ),
                Locale::Zh => format!(
                    "源文件（云端 {} 个 / 本地 {} 个）",
                    self.editing_notebook.source_count,
                    self.editing_notebook.sources.len()
                ),
            };
            let mut sources_col = column![
                row![
                    text(sources_header)
                        .size(12.5)
                        .font(font_medium())
                        .color(text_secondary),
                    space::horizontal(),
                    button(
                        row![
                            Icon::Plus.view(13.0, accent),
                            text(t(loc, "로컬 소스 추가")).size(12).color(accent),
                        ]
                        .spacing(4)
                        .align_y(Alignment::Center),
                    )
                    .on_press(Message::AddNotebookSource)
                    .padding([4, 10])
                    .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 10.0)),
                ]
                .align_y(Alignment::Center),
            ]
            .spacing(6);

            let mut emoji_row = row![
                text(t(loc, "아이콘 선택"))
                    .size(12)
                    .font(font_medium())
                    .color(text_secondary),
            ]
            .spacing(6)
            .align_y(Alignment::Center);
            for em in ["", "📓", "📚", "💡", "🔬", "💻", "🎨", "🧭", "📌"] {
                let is_cur = self.editing_notebook.emoji.trim() == em;
                let label = if em.is_empty() { "·" } else { em };
                emoji_row = emoji_row.push(
                    button(text(label).size(14))
                        .on_press(Message::NotebookEmojiChanged(em.to_string()))
                        .padding([3, 7])
                        .style(move |_, status| {
                            let h = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if is_cur {
                                    accent_soft
                                } else if h {
                                    bg_hover
                                } else {
                                    bg_chip
                                })),
                                text_color: text_primary,
                                border: Border {
                                    radius: 8.0.into(),
                                    width: 1.0,
                                    color: if is_cur { accent } else { border_subtle },
                                },
                                ..button::Style::default()
                            }
                        }),
                );
            }

            let url_source_row = row![
                text_input(
                    t(loc, "웹사이트/YouTube URL 입력..."),
                    &self.notebook_url_draft,
                )
                .on_input(Message::NotebookUrlDraftChanged)
                .on_submit(Message::AddNotebookUrlSource)
                .size(12.5)
                .padding([7, 10])
                .width(Fill)
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                }),
                button(text(t(loc, "URL 추가")).size(12).font(font_medium()).color(accent))
                    .on_press(Message::AddNotebookUrlSource)
                    .padding([7, 12])
                    .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 10.0)),
            ]
            .spacing(8)
            .align_y(Alignment::Center);

            let text_source_row = row![
                text_input(
                    t(loc, "참고 텍스트 붙여넣기..."),
                    &self.notebook_text_draft,
                )
                .on_input(Message::NotebookTextDraftChanged)
                .on_submit(Message::AddNotebookTextSource)
                .size(12.5)
                .padding([7, 10])
                .width(Fill)
                .style(move |_, _| text_input::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    icon: text_muted,
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                }),
                button(text(t(loc, "텍스트 추가")).size(12).font(font_medium()).color(accent))
                    .on_press(Message::AddNotebookTextSource)
                    .padding([7, 12])
                    .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 10.0)),
            ]
            .spacing(8)
            .align_y(Alignment::Center);

            sources_col = sources_col.push(emoji_row).push(url_source_row).push(text_source_row);

            for (i, src) in self.editing_notebook.sources.iter().enumerate() {
                sources_col = sources_col.push(
                    row![
                        Icon::AttachFile.view(13.0, text_secondary),
                        text(truncate_single_line(src, 60))
                            .size(12.5)
                            .color(text_primary)
                            .width(Fill),
                        button(container(Icon::Close.view(12.0, text_secondary)).center(Fill))
                            .on_press(Message::RemoveNotebookSource(i))
                            .padding(0)
                            .width(Length::Fixed(22.0))
                            .height(Length::Fixed(22.0))
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                            }),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                );
            }

            let notes_ed = text_editor(&self.notebook_notes_editor)
                .placeholder(t(loc, "노트북 메모나 참고 컨텍스트를 적어 두세요..."))
                .on_action(Message::NotebookNotesAction)
                .height(Length::Fixed(104.0))
                .size(13.5)
                .padding(10)
                .style(move |_, _| text_editor::Style {
                    background: Background::Color(bg_chip),
                    border: Border {
                        radius: 12.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    placeholder: text_muted,
                    value: text_primary,
                    selection: accent_soft,
                });

            let mut footer_btns = row![
                button(
                    text(t(loc, "저장"))
                        .size(13)
                        .font(font_medium())
                        .color(accent_fg),
                )
                .on_press(Message::SaveNotebook)
                .padding([8, 16])
                .style(move |_, _| button::Style {
                    background: Some(Background::Color(accent)),
                    text_color: accent_fg,
                    border: Border {
                        radius: 12.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }),
                button(
                    row![
                        Icon::Sparkle.view(14.0, accent),
                        text(t(loc, "이 노트북으로 채팅"))
                            .size(13)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(6)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::ChatWithNotebook)
                .padding([8, 14])
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if h { bg_hover } else { accent_soft })),
                        text_color: accent,
                        border: Border {
                            radius: 12.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
                space::horizontal(),
            ]
            .spacing(8)
            .align_y(Alignment::Center);

            if !self.editing_notebook.id.is_empty() && !self.editing_notebook.is_remote {
                footer_btns = footer_btns.push(
                    button(text(t(loc, "삭제")).size(12.5).color(danger))
                        .on_press(Message::DeleteNotebook(self.editing_notebook.id.clone()))
                        .padding([7, 12])
                        .style(move |_, status| ghost_btn_style(status, bg_hover, danger, 10.0)),
                );
            }

            let editor_card = container(
                column![
                    row![
                        text(t(loc, "노트북 상세 / 편집"))
                            .size(14.5)
                            .font(font_semibold())
                            .color(text_strong),
                        space::horizontal(),
                        button(container(Icon::Close.view(15.0, text_secondary)).center(Fill))
                            .on_press(Message::CloseNotebookEditor)
                            .padding(0)
                            .width(Length::Fixed(28.0))
                            .height(Length::Fixed(28.0))
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_primary, 14.0)
                            }),
                    ]
                    .align_y(Alignment::Center),
                    title_in,
                    desc_in,
                    sources_col,
                    notes_ed,
                    footer_btns,
                ]
                .spacing(12),
            )
            .padding(16)
            .width(Fill)
            .style(move |_| card_style(bg_composer, border_subtle));

            page = page.push(editor_card);
        }

        page = page.push(grid);
        self.wrap_section_page(page)
    }

    /// Gems 허브 페이지 (`더보기 -> Gems`): 내 Gem + 공식 Gem 카드 그리드.
    pub(crate) fn view_gems_hub(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;

        let header = column![
            row![
                Icon::Gem.view(24.0, accent),
                text("Gems")
                    .size(26)
                    .font(font_semibold())
                    .color(text_strong),
            ]
            .spacing(10)
            .align_y(Alignment::Center),
            text(t(
                loc,
                "특정 목적에 맞춰 미리 구성된 맞춤형 Gemini 어시스턴트를 선택하세요.",
            ))
            .size(13)
            .color(text_secondary),
        ]
        .spacing(4);

        let mut grid = column![].spacing(12);
        if self.bots.is_empty() {
            if self.bots_loading {
                grid = grid.push(crate::loading::gems_grid(pal, self.loading_phase));
            } else {
                grid = grid.push(
                    container(
                        text(t(loc, "표시할 Gem이 없습니다."))
                            .size(13.5)
                            .color(text_secondary),
                    )
                    .padding(24)
                    .width(Fill)
                    .style(move |_| card_style(bg_composer, border_subtle)),
                );
            }
        } else {
            for pair in self.bots.chunks(2) {
                let mut r = row![].spacing(12).width(Fill);
                for bot in pair {
                    let tag = if bot.is_custom {
                        t(loc, "내 Gem")
                    } else {
                        t(loc, "Google 공식")
                    };
                    r = r.push(
                        button(
                            column![
                                row![
                                    container(Icon::Gem.view(17.0, accent))
                                        .width(Length::Fixed(34.0))
                                        .height(Length::Fixed(34.0))
                                        .align_x(Alignment::Center)
                                        .align_y(Alignment::Center)
                                        .style(move |_| container::Style {
                                            background: Some(Background::Color(accent_soft)),
                                            border: Border {
                                                radius: 10.0.into(),
                                                ..Border::default()
                                            },
                                            ..container::Style::default()
                                        }),
                                    space::horizontal(),
                                    container(text(tag).size(11).color(text_secondary))
                                        .padding([2, 8])
                                        .style(move |_| container::Style {
                                            background: Some(Background::Color(bg_chip)),
                                            border: Border {
                                                radius: 8.0.into(),
                                                ..Border::default()
                                            },
                                            ..container::Style::default()
                                        }),
                                ]
                                .align_y(Alignment::Center),
                                text(&bot.name)
                                    .size(15)
                                    .font(font_semibold())
                                    .color(text_strong),
                                text(truncate_single_line(&bot.description, 88))
                                    .size(12.5)
                                    .color(text_secondary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            ]
                            .spacing(8),
                        )
                        .on_press(Message::SwitchSection(ActiveSection::Gem(bot.id.clone())))
                        .padding(16)
                        .width(Fill)
                        .style(move |_, status| {
                            let h = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if h {
                                    bg_hover
                                } else {
                                    bg_composer
                                })),
                                text_color: text_primary,
                                border: Border {
                                    radius: 16.0.into(),
                                    width: 1.0,
                                    color: border_subtle,
                                },
                                ..button::Style::default()
                            }
                        }),
                    );
                }
                if pair.len() == 1 {
                    r = r.push(space::horizontal().width(Fill));
                }
                grid = grid.push(r);
            }
        }

        self.wrap_section_page(column![header, grid].spacing(18))
    }

    /// 개별 Gem 랜딩 페이지.
    pub(crate) fn view_gem_landing(&self, bot_id: &str) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;

        let Some(bot) = self.find_bot(bot_id) else {
            if self.bots_loading {
                return self.wrap_section_page(column![crate::loading::gem_landing(
                    pal,
                    self.loading_phase
                )]);
            }
            return self.wrap_section_page(column![
                text(t(loc, "선택한 Gem을 찾을 수 없습니다."))
                    .size(15)
                    .color(text_secondary),
            ]);
        };

        let header = row![
            column![
                row![
                    Icon::Gem.view(22.0, accent),
                    text(&bot.name)
                        .size(26)
                        .font(font_semibold())
                        .color(text_strong),
                ]
                .spacing(10)
                .align_y(Alignment::Center),
                text(&bot.description).size(13.5).color(text_secondary),
            ]
            .spacing(6),
            space::horizontal(),
            button(text(t(loc, "Gems 목록")).size(12.5).color(text_secondary))
                .on_press(Message::SwitchSection(ActiveSection::GemsHub))
                .padding([6, 12])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 10.0)),
        ]
        .align_y(Alignment::Center);

        let mut starters_col = column![].spacing(10);
        let list: Vec<String> = if bot.starters.is_empty() {
            vec![match loc {
                Locale::Ko => format!(
                    "{} 역할로 어떤 도움을 받을 수 있는지 예시를 알려 주세요.",
                    bot.name
                ),
                Locale::En => {
                    format!("Show me examples of how you can help me as {}.", bot.name)
                }
                Locale::Ja => {
                    format!("{} としてどのようにサポートできるか例を教えてください。", bot.name)
                }
                Locale::Zh => {
                    format!("请举例说明作为 {} 你能如何帮助我。", bot.name)
                }
            }]
        } else {
            bot.starters.clone()
        };
        for st in list {
            let prompt_clone = st.clone();
            starters_col = starters_col.push(
                button(
                    row![
                        Icon::Sparkle.view(15.0, accent),
                        text(st)
                            .size(13.5)
                            .color(text_primary)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    ]
                    .spacing(10)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::StartBotPrompt(bot.id.clone(), prompt_clone))
                .padding([13, 16])
                .width(Fill)
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if h { bg_hover } else { bg_composer })),
                        text_color: text_primary,
                        border: Border {
                            radius: 14.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..button::Style::default()
                    }
                }),
            );
        }

        let start_chat_btn = button(
            row![
                Icon::NewChat.view(14.0, accent),
                text(t(loc, "이 Gem으로 자유 대화 시작"))
                    .size(13)
                    .font(font_medium())
                    .color(accent),
            ]
            .spacing(6)
            .align_y(Alignment::Center),
        )
        .on_press(Message::StartBotChat(bot.id.clone()))
        .padding([9, 15])
        .style(move |_, status| {
            let h = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if h { bg_hover } else { accent_soft })),
                text_color: accent,
                border: Border {
                    radius: 14.0.into(),
                    ..Border::default()
                },
                ..button::Style::default()
            }
        });

        self.wrap_section_page(column![header, starters_col, start_chat_btn].spacing(18))
    }

    /// 동영상 스튜디오 페이지 (공식 앱 1:1): 상단 5카테고리 필 + 3열 비주얼 카드 + 하단 플로팅 컴포저(3분할 필).
    pub(crate) fn view_videos(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let is_dark = pal.is_dark;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        // 1. 상단 중앙 5카테고리 필 (모두 | 스타일 | GIF | 축하 행사 | 크리에이터)
        let cat_pill = |code: &'static str, label: &'static str| {
            let active = self.video_category == code;
            button(
                text(label)
                    .size(13)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { accent } else { text_primary }),
            )
            .on_press(Message::SetVideoCategory(code.into()))
            .padding([7, 15])
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        accent_soft
                    } else if h {
                        bg_hover
                    } else {
                        bg_chip
                    })),
                    text_color: if active { accent } else { text_primary },
                    border: Border {
                        radius: 18.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            })
        };

        let cat_row = row![
            cat_pill("all", t(loc, "모두")),
            cat_pill("style", t(loc, "스타일")),
            cat_pill("gif", "GIF"),
            cat_pill("celebrate", t(loc, "축하 행사")),
            cat_pill("creator", t(loc, "크리에이터")),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        // 2. 3열 대형 라운드 비주얼 템플릿 카드 그리드
        let templates: [(&'static str, &'static str, &'static str, Color); 6] = [
            (
                "style",
                "인디 파스텔",
                "파스텔 톤 영화 세트장 속 대칭 구도의 시네마틱 숏",
                Color::from_rgb(0.42, 0.56, 0.66),
            ),
            (
                "creator",
                "축소",
                "광활한 노을 풍경 속 인물을 뒤로 천천히 줌아웃하는 드론 숏",
                Color::from_rgb(0.76, 0.60, 0.42),
            ),
            (
                "creator",
                "과학 개념",
                "우주와 물리 법칙을 홀로그램 궤도로 시각화하는 교육 영상",
                Color::from_rgb(0.24, 0.36, 0.48),
            ),
            (
                "gif",
                "작은 세상",
                "초록빛 숲속을 360도 미니어처 행성처럼 감싸는 타임랩스",
                Color::from_rgb(0.32, 0.54, 0.44),
            ),
            (
                "style",
                "새벽 한옥",
                "새벽 안개가 피어오르는 한옥 마을을 천천히 걷는 1인칭 시점 시네마틱 영상",
                Color::from_rgb(0.46, 0.44, 0.62),
            ),
            (
                "celebrate",
                "라떼 아트",
                "아늑한 카페 테이블 위 따뜻한 라떼 아트가 완성되는 클로즈업 슬로우 모션",
                Color::from_rgb(0.68, 0.48, 0.42),
            ),
        ];

        let visible_tpls: Vec<_> = templates
            .iter()
            .filter(|(cat, _, _, _)| self.video_category == "all" || self.video_category == *cat)
            .collect();

        let mut grid = column![].spacing(12).width(Fill);
        for chunk in visible_tpls.chunks(3) {
            let mut r = row![].spacing(12).width(Fill);
            for (_, name, prompt, tint) in chunk {
                let selected = self.video_selected_template.as_deref() == Some(*name);
                let bg = *tint;
                let card_visual = container(
                    column![
                        row![
                            space::horizontal(),
                            Icon::Video.view(18.0, Color::from_rgba(1.0, 1.0, 1.0, 0.72)),
                        ],
                        space::vertical(),
                        text(t(loc, name))
                            .size(14.5)
                            .font(font_semibold())
                            .color(Color::WHITE),
                    ]
                    .height(Fill),
                )
                .padding(16)
                .width(Fill)
                .height(Length::Fixed(132.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg)),
                    border: Border {
                        radius: 22.0.into(),
                        width: if selected { 2.5 } else { 0.0 },
                        color: accent,
                    },
                    ..container::Style::default()
                });

                r = r.push(
                    button(card_visual)
                        .on_press(Message::SelectVideoTemplate(
                            (*name).into(),
                            t(loc, prompt).into(),
                        ))
                        .padding(0)
                        .width(Fill)
                        .style(|_, _| button::Style::default()),
                );
            }
            for _ in chunk.len()..3 {
                r = r.push(space::horizontal().width(Fill));
            }
            grid = grid.push(r);
        }

        // 3. 하단 플로팅 둥근 컴포저 카드 (선택 템플릿 + 입력창 + `+` / `[동영상]` / 모델 / `↑` + 3분할 필)
        let mut comp_col = column![].spacing(10);

        if let Some(tpl_name) = &self.video_selected_template {
            comp_col = comp_col.push(
                container(
                    row![
                        Icon::Video.view(13.0, accent),
                        text(t(loc, tpl_name))
                            .size(12.5)
                            .font(font_medium())
                            .color(accent),
                        button(container(Icon::Close.view(11.0, accent)).center(Fill))
                            .on_press(Message::ClearVideoTemplate)
                            .padding(0)
                            .width(Length::Fixed(18.0))
                            .height(Length::Fixed(18.0))
                            .style(move |_, status| ghost_btn_style(status, bg_hover, accent, 9.0)),
                    ]
                    .spacing(6)
                    .align_y(Alignment::Center),
                )
                .padding([4, 10])
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent_soft)),
                    border: Border {
                        radius: 14.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            );
        }

        let prompt_in = text_input(t(loc, "동영상 장면을 설명하세요"), &self.video_prompt_draft)
            .on_input(Message::VideoPromptChanged)
            .on_submit(Message::GenerateVideoPrompt)
            .size(14.5)
            .padding([8, 6])
            .style(move |_, _| text_input::Style {
                background: Background::Color(Color::TRANSPARENT),
                border: Border::default(),
                icon: text_muted,
                placeholder: text_muted,
                value: text_primary,
                selection: accent_soft,
            });

        let model_label = self
            .selected_model()
            .map(|m| m.pill_label().to_string())
            .unwrap_or_else(|| "Veo".into());
        let send_bg = mix(bg_composer, accent, if is_dark { 0.30 } else { 0.22 });
        let send_bg_hover = mix(bg_composer, accent, if is_dark { 0.42 } else { 0.34 });

        let mid_bar = row![
            button(container(Icon::Plus.view(18.0, text_primary)).center(Fill))
                .on_press(Message::OpenFilePicker)
                .padding(0)
                .width(Length::Fixed(32.0))
                .height(Length::Fixed(32.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 16.0)),
            container(
                row![
                    Icon::Video.view(14.0, text_primary),
                    text(pick(loc, "동영상", "Video", "動画", "视频"))
                        .size(12.5)
                        .font(font_medium())
                        .color(text_primary),
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .padding([6, 12])
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_chip)),
                border: Border {
                    radius: 16.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            }),
            space::horizontal(),
            text(model_label)
                .size(12.5)
                .font(font_medium())
                .color(text_secondary),
            button(container(Icon::ArrowUp.view(16.0, text_strong)).center(Fill))
                .on_press(Message::GenerateVideoPrompt)
                .padding(0)
                .width(Length::Fixed(34.0))
                .height(Length::Fixed(34.0))
                .style(move |_, status| {
                    let h = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if h { send_bg_hover } else { send_bg })),
                        text_color: text_strong,
                        border: Border {
                            radius: 17.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        let next_dur = match self.video_duration.as_str() {
            "5초" => "8초",
            "8초" => "10초",
            _ => "5초",
        };
        let next_aspect = if self.video_aspect == "16:9" {
            "9:16"
        } else {
            "16:9"
        };
        let aspect_text = if self.video_aspect == "16:9" {
            format!("{} (16:9)", t(loc, "가로"))
        } else {
            format!("{} (9:16)", t(loc, "세로"))
        };
        let style_text = self
            .video_selected_template
            .as_deref()
            .map(|s| t(loc, s))
            .unwrap_or_else(|| t(loc, "형식"));

        let opt_pill = |label: String, msg: Message| {
            button(
                row![
                    space::horizontal(),
                    text(label).size(12.5).font(font_medium()).color(text_primary),
                    Icon::ChevronDown.view(14.0, text_secondary),
                    space::horizontal(),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .on_press(msg)
            .padding([8, 10])
            .width(Fill)
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if h {
                        bg_hover
                    } else {
                        Color::TRANSPARENT
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 18.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    ..button::Style::default()
                }
            })
        };

        let next_format = if self.video_format == "gif" {
            "video"
        } else {
            "gif"
        };
        let format_label = if self.video_format == "gif" {
            t(loc, "형식: GIF")
        } else {
            t(loc, "형식: 동영상")
        };

        let bottom_pills = row![
            opt_pill(
                t(loc, &self.video_duration).to_string(),
                Message::SetVideoDuration(next_dur.into()),
            ),
            opt_pill(aspect_text, Message::SetVideoAspect(next_aspect.into())),
            opt_pill(
                format_label.to_string(),
                Message::SetVideoFormat(next_format.into()),
            ),
            opt_pill(
                style_text.to_string(),
                Message::SetVideoCategory(
                    if self.video_category == "style" {
                        "all"
                    } else {
                        "style"
                    }
                    .into()
                ),
            ),
        ]
        .spacing(8)
        .width(Fill);

        comp_col = comp_col.push(prompt_in).push(mid_bar).push(bottom_pills);

        let shadow_alpha = if is_dark { 0.34 } else { 0.08 };
        let floating_composer = container(comp_col)
            .padding(Padding {
                top: 14.0,
                right: 16.0,
                bottom: 14.0,
                left: 16.0,
            })
            .max_width(WELCOME_MAX_WIDTH)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_composer)),
                border: Border {
                    radius: 24.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                    offset: Vector::new(0.0, 6.0),
                    blur_radius: 22.0,
                },
                ..container::Style::default()
            });

        let top_scroll = self.wrap_section_page(
            column![cat_row, grid]
                .spacing(18)
                .align_x(Alignment::Center),
        );
        let dock = container(floating_composer)
            .padding(Padding {
                top: 6.0,
                right: 24.0,
                bottom: 16.0,
                left: 24.0,
            })
            .center_x(Fill)
            .width(Fill);

        column![top_scroll, dock].width(Fill).height(Fill).into()
    }

    /// 맞춤설정 페이지 (공식 앱 1:1): 상단 3탭(`탐색` | `커넥터` | `스킬`) + 제목/검색창 + 2열 깔끔한 카드 리스트.
    pub(crate) fn view_personalize(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let accent_fg = pal.accent_fg;
        let accent_soft = pal.accent_soft;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        // 1. 상단 3개 세그먼트 탭 (탐색 | 커넥터 | 스킬)
        let tab_btn = |code: &'static str, label: &'static str| {
            let active = self.personalize_tab == code;
            button(
                text(label)
                    .size(13)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { text_strong } else { text_secondary }),
            )
            .on_press(Message::SetPersonalizeTab(code.into()))
            .padding([7, 18])
            .style(move |_, status| {
                let h = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        bg_composer
                    } else if h {
                        bg_hover
                    } else {
                        Color::TRANSPARENT
                    })),
                    text_color: if active { text_strong } else { text_secondary },
                    border: Border {
                        radius: 16.0.into(),
                        ..Border::default()
                    },
                    shadow: if active {
                        Shadow {
                            color: Color::from_rgba(0.0, 0.0, 0.0, 0.08),
                            offset: Vector::new(0.0, 1.0),
                            blur_radius: 4.0,
                        }
                    } else {
                        Shadow::default()
                    },
                    ..button::Style::default()
                }
            })
        };

        let tabs = container(
            row![
                tab_btn("explore", t(loc, "탐색")),
                tab_btn("connectors", pick(loc, "커넥터", "Connectors", "コネクタ", "连接器")),
                tab_btn("skills", pick(loc, "스킬", "Skills", "スキル", "技能")),
            ]
            .spacing(4)
            .align_y(Alignment::Center),
        )
        .padding(4)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 20.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        // 2. 헤더 + 우측 검색창
        let search_box = container(
            row![
                Icon::Search.view(15.0, text_muted),
                text_input(t(loc, "검색"), &self.personalize_search)
                    .on_input(Message::PersonalizeSearchChanged)
                    .size(13)
                    .padding([4, 4])
                    .style(move |_, _| text_input::Style {
                        background: Background::Color(Color::TRANSPARENT),
                        border: Border::default(),
                        icon: text_muted,
                        placeholder: text_muted,
                        value: text_primary,
                        selection: accent_soft,
                    }),
            ]
            .spacing(6)
            .align_y(Alignment::Center),
        )
        .padding([5, 12])
        .width(Length::Fixed(220.0))
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_composer)),
            border: Border {
                radius: 20.0.into(),
                width: 1.0,
                color: border_subtle,
            },
            ..container::Style::default()
        });

        let header = row![
            column![
                text(t(loc, "Gemini 맞춤설정"))
                    .size(26)
                    .font(font_semibold())
                    .color(text_strong),
                text(t(
                    loc,
                    "앱과 스킬을 추가하여 더 스마트해진 Gemini를 경험해 보세요",
                ))
                .size(13)
                .color(text_secondary),
            ]
            .spacing(4)
            .width(Fill),
            search_box,
        ]
        .spacing(16)
        .align_y(Alignment::Center);

        let q = self.personalize_search.trim().to_ascii_lowercase();
        let mut page = column![container(tabs).center_x(Fill).width(Fill), header].spacing(18);

        if self.personalize_tab == "skills" {
            // 스킬 탭: 검색 필터 + 서버 스킬 토글 카드
            let skills_card = self.view_server_skills_card(bg_composer);
            page = page.push(skills_card);
        } else if self.personalize_tab == "connectors" {
            // 커넥터 탭: 로컬 연동 MCP 서버 + 기본 Workspace 커넥터 2열
            let mut conn_col = column![
                text(t(loc, "로컬 연동 MCP 및 원격 도구"))
                    .size(15)
                    .font(font_semibold())
                    .color(text_strong),
            ]
            .spacing(10);

            let mcp_filtered: Vec<_> = self
                .remote_status
                .mcp_servers
                .iter()
                .filter(|s| {
                    q.is_empty()
                        || s.display_name.to_ascii_lowercase().contains(&q)
                        || s.server_id.to_ascii_lowercase().contains(&q)
                })
                .collect();

            if mcp_filtered.is_empty() {
                conn_col = conn_col.push(
                    container(
                        row![
                            Icon::Laptop.view(18.0, text_secondary),
                            text(pick(
                                loc,
                                "연동된 로컬 MCP 서버가 없습니다. 설정에서 원격 도구와 MCP를 관리할 수 있습니다.",
                                "No local MCP servers configured. Manage remote tools in Settings.",
                                "連携されているローカル MCP サーバーがありません。設定でリモートツールと MCP を管理できます。",
                                "未配置本地 MCP 服务器。可在设置中管理远程工具与 MCP。",
                            ))
                            .size(13)
                            .color(text_secondary)
                            .width(Fill),
                            button(text(t(loc, "태스크 · 원격 설정")).size(12.5).color(accent))
                                .on_press(Message::OpenSettingsModal)
                                .padding([6, 12])
                                .style(move |_, status| {
                                    ghost_btn_style(status, accent_soft, accent, 12.0)
                                }),
                        ]
                        .spacing(10)
                        .align_y(Alignment::Center),
                    )
                    .padding(16)
                    .width(Fill)
                    .style(move |_| card_style(bg_composer, border_subtle)),
                );
            } else {
                for pair in mcp_filtered.chunks(2) {
                    let mut r = row![].spacing(12).width(Fill);
                    for srv in pair {
                        let name = if !srv.display_name.is_empty() {
                            srv.display_name.as_str()
                        } else {
                            srv.server_id.as_str()
                        };
                        r = r.push(
                            container(
                                row![
                                    container(Icon::Laptop.view(17.0, accent))
                                        .width(Length::Fixed(38.0))
                                        .height(Length::Fixed(38.0))
                                        .center(Length::Fixed(38.0))
                                        .style(move |_| container::Style {
                                            background: Some(Background::Color(accent_soft)),
                                            border: Border {
                                                radius: 19.0.into(),
                                                ..Border::default()
                                            },
                                            ..container::Style::default()
                                        }),
                                    column![
                                        text(name)
                                            .size(14)
                                            .font(font_semibold())
                                            .color(text_strong),
                                        text(t(loc, "로컬 연동 MCP 서버"))
                                            .size(12)
                                            .color(text_secondary),
                                    ]
                                    .spacing(2)
                                    .width(Fill),
                                    container(
                                        text("MCP")
                                            .size(11)
                                            .font(font_medium())
                                            .color(text_secondary),
                                    )
                                    .padding([3, 8])
                                    .style(move |_| container::Style {
                                        background: Some(Background::Color(bg_chip)),
                                        border: Border {
                                            radius: 10.0.into(),
                                            ..Border::default()
                                        },
                                        ..container::Style::default()
                                    }),
                                ]
                                .spacing(12)
                                .align_y(Alignment::Center),
                            )
                            .padding([12, 14])
                            .width(Fill)
                            .style(move |_| card_style(bg_composer, border_subtle)),
                        );
                    }
                    if pair.len() == 1 {
                        r = r.push(space::horizontal().width(Fill));
                    }
                    conn_col = conn_col.push(r);
                }
            }
            page = page.push(conn_col);
        } else {
            // 탐색 탭: 공식 2열 `일상 도구` + 개인 인텔리전스 + 저장된 지침 + 서버 스킬 바로보기
            let everyday = [
                ("Google Drive", "드라이브 파일 검색·요약", Icon::Drive),
                ("Gmail", "이메일 검색 및 초안 작성", Icon::Sparkle),
                ("Google Calendar", "일정 조회 및 생성", Icon::Clock),
                ("YouTube", "동영상 검색 및 내용 요약", Icon::Video),
            ];
            let filtered_tools: Vec<_> = everyday
                .iter()
                .filter(|(n, d, _)| {
                    q.is_empty()
                        || n.to_ascii_lowercase().contains(&q)
                        || t(loc, d).to_ascii_lowercase().contains(&q)
                })
                .collect();

            if !filtered_tools.is_empty() {
                let mut tools_col = column![
                    text(t(loc, "일상 도구"))
                        .size(15)
                        .font(font_semibold())
                        .color(text_strong),
                ]
                .spacing(10);
                for pair in filtered_tools.chunks(2) {
                    let mut r = row![].spacing(12).width(Fill);
                    for (name, desc, icon) in pair {
                        let mention_target = (*name).to_string();
                        r = r.push(
                            container(
                                row![
                                    container(icon.view(18.0, accent))
                                        .width(Length::Fixed(40.0))
                                        .height(Length::Fixed(40.0))
                                        .center(Length::Fixed(40.0))
                                        .style(move |_| container::Style {
                                            background: Some(Background::Color(bg_chip)),
                                            border: Border {
                                                radius: 20.0.into(),
                                                ..Border::default()
                                            },
                                            ..container::Style::default()
                                        }),
                                    column![
                                        text(*name)
                                            .size(14)
                                            .font(font_semibold())
                                            .color(text_strong),
                                        text(t(loc, desc)).size(12).color(text_secondary),
                                    ]
                                    .spacing(2)
                                    .width(Fill),
                                    button(container(Icon::Plus.view(15.0, text_primary)).center(Fill))
                                        .on_press(Message::StartFeaturePrompt(
                                            0,
                                            format!("@{mention_target} "),
                                        ))
                                        .padding(0)
                                        .width(Length::Fixed(32.0))
                                        .height(Length::Fixed(32.0))
                                        .style(move |_, status| {
                                            let h = matches!(status, button::Status::Hovered);
                                            button::Style {
                                                background: Some(Background::Color(if h {
                                                    bg_hover
                                                } else {
                                                    bg_chip
                                                })),
                                                text_color: text_primary,
                                                border: Border {
                                                    radius: 16.0.into(),
                                                    ..Border::default()
                                                },
                                                ..button::Style::default()
                                            }
                                        }),
                                ]
                                .spacing(12)
                                .align_y(Alignment::Center),
                            )
                            .padding([12, 14])
                            .width(Fill)
                            .style(move |_| card_style(bg_composer, border_subtle)),
                        );
                    }
                    if pair.len() == 1 {
                        r = r.push(space::horizontal().width(Fill));
                    }
                    tools_col = tools_col.push(r);
                }
                page = page.push(tools_col);
            }

            let pi_on = self.personal_intelligence;
            let pi_card = container(
                row![
                    column![
                        row![
                            text(t(loc, "개인 인텔리전스"))
                                .size(15)
                                .font(font_semibold())
                                .color(text_strong),
                            container(text("Labs").size(11).font(font_medium()).color(accent))
                                .padding([2, 8])
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(accent_soft)),
                                    border: Border {
                                        radius: 8.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                        ]
                        .spacing(8)
                        .align_y(Alignment::Center),
                        text(t(
                            loc,
                            "이전 대화 맥락과 선호 사항을 반영해 더 개인화된 답변을 제공합니다.",
                        ))
                        .size(12.5)
                        .color(text_secondary),
                    ]
                    .spacing(4)
                    .width(Fill),
                    button(
                        text(if pi_on {
                            t(loc, "켜짐")
                        } else {
                            t(loc, "꺼짐")
                        })
                        .size(12.5)
                        .font(font_medium())
                        .color(if pi_on { accent_fg } else { text_primary }),
                    )
                    .on_press(Message::TogglePersonalIntelligence)
                    .padding([7, 16])
                    .style(move |_, status| {
                        let h = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if pi_on {
                                accent
                            } else if h {
                                bg_hover
                            } else {
                                bg_chip
                            })),
                            text_color: if pi_on { accent_fg } else { text_primary },
                            border: Border {
                                radius: 14.0.into(),
                                width: if pi_on { 0.0 } else { 1.0 },
                                color: border_subtle,
                            },
                            ..button::Style::default()
                        }
                    }),
                ]
                .spacing(14)
                .align_y(Alignment::Center),
            )
            .padding(16)
            .width(Fill)
            .style(move |_| card_style(bg_composer, border_subtle));

            let inst_input = text_input(
                t(
                    loc,
                    "Gemini가 기억해야 할 선호·응답 스타일을 입력하세요 (예: 항상 간결한 한국어 불릿으로 답변)",
                ),
                &self.custom_instructions_draft,
            )
            .on_input(Message::CustomInstructionsChanged)
            .on_submit(Message::SaveCustomInstructions)
            .size(13.5)
            .padding([11, 14])
            .style(move |_, _| text_input::Style {
                background: Background::Color(bg_chip),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                icon: text_muted,
                placeholder: text_muted,
                value: text_primary,
                selection: accent_soft,
            });

            let inst_card = container(
                column![
                    text(t(loc, "Gemini를 위한 저장된 지침"))
                        .size(15)
                        .font(font_semibold())
                        .color(text_strong),
                    text(t(
                        loc,
                        "입력한 지침은 로컬 설정에 영속 저장되며 `@user-instructions` 멘션으로도 활용할 수 있습니다.",
                    ))
                    .size(12.5)
                    .color(text_secondary),
                    inst_input,
                    row![
                        space::horizontal(),
                        button(
                            text(t(loc, "지침 저장"))
                                .size(13)
                                .font(font_medium())
                                .color(accent_fg),
                        )
                        .on_press(Message::SaveCustomInstructions)
                        .padding([8, 16])
                        .style(move |_, _| button::Style {
                            background: Some(Background::Color(accent)),
                            text_color: accent_fg,
                            border: Border {
                                radius: 12.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }),
                    ],
                ]
                .spacing(10),
            )
            .padding(16)
            .width(Fill)
            .style(move |_| card_style(bg_composer, border_subtle));

            page = page.push(pi_card).push(inst_card);
        }

        self.wrap_section_page(page)
    }

    /// 사용량 한도 전용 페이지 (공식 앱 1:1 — `설정 -> 사용량 한도`).
    pub(crate) fn view_usage_limits(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let bg_chip = pal.bg_chip;
        let accent = pal.accent;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        let tier_badge = if !self.profile.tier.is_empty() {
            self.profile.tier.to_uppercase()
        } else {
            "GEMINI".into()
        };

        let header = column![
            row![
                text(t(loc, "사용량 한도"))
                    .size(28)
                    .font(font_semibold())
                    .color(text_strong),
                container(
                    text(tier_badge)
                        .size(11.5)
                        .font(font_semibold())
                        .color(text_secondary),
                )
                .padding([4, 10])
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg_chip)),
                    border: Border {
                        radius: 8.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
                space::horizontal(),
                button(
                    row![
                        Icon::Refresh.view(14.0, text_secondary),
                        text(t(loc, "새로고침")).size(12.5).color(text_secondary),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::SwitchSection(ActiveSection::UsageLimits))
                .padding([6, 12])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 12.0)),
            ]
            .spacing(10)
            .align_y(Alignment::Center),
            text(pick(
                loc,
                "요금제의 한도에 따라 Gemini를 사용할 수 있는 시간이 결정됩니다. 고급 모델 및 기능에는 더 많은 사용량이 들 수 있습니다.",
                "Your plan determines how much you can use Gemini. Advanced models and features may use more of your limit.",
                "プランの上限に応じて Gemini を利用できる量が決まります。高度なモデルや機能ではより多くの使用量を消費する場合があります。",
                "你的套餐额度决定了可使用 Gemini 的时长与次数。高级模型和功能可能会消耗更多额度。",
            ))
            .size(13)
            .color(text_secondary),
            text(t(loc, "방금 업데이트됨")).size(12).color(text_muted),
        ]
        .spacing(8);

        let meter_bar = |pct: i32| -> Element<'_, Message> {
            let clamped = pct.clamp(0, 100) as u16;
            let fill_p = clamped.max(if pct > 0 { 2 } else { 0 });
            let rem_p = 100u16.saturating_sub(fill_p);
            let mut bar = row![].width(Fill).height(Length::Fixed(8.0));
            if fill_p > 0 {
                bar = bar.push(
                    container(space::horizontal())
                        .width(Length::FillPortion(fill_p))
                        .height(Fill)
                        .style(move |_| container::Style {
                            background: Some(Background::Color(accent)),
                            border: Border {
                                radius: 4.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        }),
                );
            }
            if rem_p > 0 {
                bar = bar.push(space::horizontal().width(Length::FillPortion(rem_p)));
            }
            container(bar)
                .width(Fill)
                .height(Length::Fixed(8.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg_chip)),
                    border: Border {
                        radius: 4.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                })
                .into()
        };

        let mut rows_col = column![].spacing(0);
        if let Some(u) = &self.usage_info {
            if u.buckets.is_empty() {
                rows_col = rows_col.push(
                    container(
                        text(t(loc, "현재 표시할 사용량 한도 버킷이 없습니다."))
                            .size(13)
                            .color(text_secondary),
                    )
                    .padding(20)
                    .width(Fill),
                );
            } else {
                for (b_idx, b) in u.buckets.iter().enumerate() {
                    if b_idx > 0 {
                        rows_col = rows_col.push(thin_divider(border_subtle));
                    }
                    let pct = (b.used_ratio.clamp(0.0, 1.0) * 100.0).round() as i32;
                    let used_txt = match loc {
                        Locale::Ko => format!("{pct}% 사용됨"),
                        Locale::En => format!("{pct}% used"),
                        Locale::Ja => format!("{pct}% 使用済み"),
                        Locale::Zh => format!("已使用 {pct}%"),
                    };
                    let bucket_label: &str = match loc {
                        Locale::Ko => b.label.as_str(),
                        Locale::En => match b.label.trim() {
                            "주간 한도" => "Weekly limit",
                            "현재 사용량" => "Current usage",
                            "사용량 한도" => "Usage limit",
                            other => other,
                        },
                        Locale::Ja => match b.label.trim() {
                            "주간 한도" => "週間上限",
                            "현재 사용량" => "現在の使用量",
                            "사용량 한도" => "使用量上限",
                            other => other,
                        },
                        Locale::Zh => match b.label.trim() {
                            "주간 한도" => "每周限额",
                            "현재 사용량" => "当前使用量",
                            "사용량 한도" => "使用限额",
                            other => other,
                        },
                    };
                    let reset_txt = format_usage_reset_secs(b.reset_at_unix, loc);

                    rows_col = rows_col.push(
                        container(
                            column![
                                row![
                                    text(bucket_label)
                                        .size(15)
                                        .font(font_semibold())
                                        .color(text_strong),
                                    space::horizontal(),
                                    text(used_txt)
                                        .size(13.5)
                                        .font(font_medium())
                                        .color(text_primary),
                                ]
                                .align_y(Alignment::Center),
                                meter_bar(pct),
                                text(reset_txt).size(12.5).color(text_secondary),
                            ]
                            .spacing(10),
                        )
                        .padding([18, 20])
                        .width(Fill),
                    );
                }
            }
        } else if self.usage_loading {
            rows_col = rows_col.push(crate::loading::usage_limits(pal, self.loading_phase));
        } else {
            rows_col = rows_col.push(
                container(
                    text(t(loc, "사용량 한도 정보를 불러올 수 없습니다."))
                        .size(13.5)
                        .color(text_secondary),
                )
                .padding(22)
                .width(Fill),
            );
        }

        if let Some(q) = &self.quota_info
            && !q.quotas.is_empty()
        {
            for item in &q.quotas {
                let rem_ratio = if item.max_quota > 0.0 {
                    (item.available_quota / item.max_quota).clamp(0.0, 1.0)
                } else {
                    (1.0 - (item.percentage.clamp(0, 100) as f32 / 100.0)).clamp(0.0, 1.0)
                };
                let pct = (rem_ratio * 100.0).round() as i32;
                let detail = if item.max_quota > 0.0 {
                    format!(
                        "{:.0} / {:.0} ({}%)",
                        item.available_quota, item.max_quota, pct
                    )
                } else {
                    format!("{pct}%")
                };
                rows_col = rows_col.push(thin_divider(border_subtle)).push(
                    container(
                        column![
                            row![
                                text(t(loc, "실시간 쿼터"))
                                    .size(15)
                                    .font(font_semibold())
                                    .color(text_strong),
                                space::horizontal(),
                                text(detail).size(13).color(text_secondary),
                            ]
                            .align_y(Alignment::Center),
                            meter_bar(pct),
                        ]
                        .spacing(10),
                    )
                    .padding([18, 20])
                    .width(Fill),
                );
            }
        }

        let card = container(rows_col)
            .width(Fill)
            .style(move |_| group_card_style(bg_composer, border_subtle));

        self.wrap_section_page(column![header, card].spacing(20))
    }
}

fn format_usage_reset_secs(reset_at_unix: i64, locale: Locale) -> String {
    if reset_at_unix <= 0 {
        return String::new();
    }
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0);
    let diff = reset_at_unix - now;
    if diff <= 0 {
        return t(locale, "곧 초기화됨").to_string();
    }
    let days = diff / 86_400;
    let hours = (diff % 86_400) / 3_600;
    let mins = (diff % 3_600) / 60;
    match locale {
        Locale::Ko => {
            if days > 0 {
                format!("약 {days}일 {hours}시간 후 초기화")
            } else if hours > 0 {
                format!("약 {hours}시간 {mins}분 후 초기화")
            } else {
                format!("약 {mins}분 후 초기화")
            }
        }
        Locale::En => {
            if days > 0 {
                format!("Resets in about {days}d {hours}h")
            } else if hours > 0 {
                format!("Resets in about {hours}h {mins}m")
            } else {
                format!("Resets in about {mins}m")
            }
        }
        Locale::Ja => {
            if days > 0 {
                format!("約 {days}日 {hours}時間後にリセット")
            } else if hours > 0 {
                format!("約 {hours}時間 {mins}分後にリセット")
            } else {
                format!("約 {mins}分後にリセット")
            }
        }
        Locale::Zh => {
            if days > 0 {
                format!("约 {days} 天 {hours} 小时后重置")
            } else if hours > 0 {
                format!("约 {hours} 小时 {mins} 分钟后重置")
            } else {
                format!("约 {mins} 分钟后重置")
            }
        }
    }
}

/// 서버에서 영문 기본 템플릿으로 내려오는 추천 예약 5종을 현재 UI 로케일에 맞게 현지화한다.
fn localize_recommended_schedule<'a>(
    locale: Locale,
    title: &'a str,
    desc: &'a str,
) -> (&'a str, &'a str) {
    match locale {
        Locale::En => (title, desc),
        Locale::Ko => match title.trim() {
            "Organize my subscriptions" => (
                "내 구독 관리",
                "매주 Gmail을 확인하고 해지할 만한 구독 서비스를 추천해 줘.",
            ),
            "Recommend wellness tips" => (
                "웰니스 팁 추천하기",
                "최신 건강 연구를 기반으로 한 주간 웰니스 관련 정보를 요약해 줘.",
            ),
            "Recommend local events" => (
                "지역 행사 추천하기",
                "내 관심분야에 맞는 지역 행사를 찾아서 내 일정에 추가해 줘.",
            ),
            "Draft email responses" => (
                "이메일 답장 초안 작성하기",
                "받은편지함에서 새 이메일을 확인하고 요약한 후 답장 초안을 작성해 줘.",
            ),
            "Create a work progress report" => (
                "업무 진행 상황 보고서 만들기",
                "내 Calendar 및 Gmail 활동을 바탕으로 일일 요약을 작성해 줘.",
            ),
            _ => (title, desc),
        },
        Locale::Ja => match title.trim() {
            "Organize my subscriptions" => (
                "サブスクリプションを整理",
                "毎週 Gmail を確認して、解約候補のサブスクリプションを提案して。",
            ),
            "Recommend wellness tips" => (
                "ウェルネスのヒントを提案",
                "最新の健康研究をもとに週間ウェルネス情報を要約して。",
            ),
            "Recommend local events" => (
                "地域のイベントをおすすめ",
                "関心に合った地域のイベントを探してカレンダーに追加して。",
            ),
            "Draft email responses" => (
                "メール返信の下書きを作成",
                "受信トレイの新着メールを確認・要約し、返信の下書きを作成して。",
            ),
            "Create a work progress report" => (
                "業務進捗レポートを作成",
                "Calendar と Gmail のアクティビティをもとに日次サマリーを作成して。",
            ),
            _ => (title, desc),
        },
        Locale::Zh => match title.trim() {
            "Organize my subscriptions" => (
                "整理我的订阅",
                "每周检查我的 Gmail，推荐可以退订的订阅服务。",
            ),
            "Recommend wellness tips" => (
                "推荐健康生活建议",
                "根据最新健康研究总结每周健康养生要点。",
            ),
            "Recommend local events" => (
                "推荐本地活动",
                "查找符合我兴趣的本地活动，并添加到我的日程中。",
            ),
            "Draft email responses" => (
                "起草邮件回复",
                "查看收件箱中的新邮件，总结要点并起草回复。",
            ),
            "Create a work progress report" => (
                "生成工作进度报告",
                "根据我的日历和 Gmail 活动生成每日工作摘要。",
            ),
            _ => (title, desc),
        },
    }
}
